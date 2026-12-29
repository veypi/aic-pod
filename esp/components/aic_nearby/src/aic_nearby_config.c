#include "aic_nearby_config.h"

#include "aic_nearby.h"
#include "cJSON.h"

#include "esp_heap_caps.h"
#include "esp_log.h"
#include "esp_mac.h"
#include "aic_sha256.h"
#include "aic_protocol.h"
#include "nvs.h"
#include "nvs_flash.h"

#include "nimble/nimble_port.h"
#include "nimble/nimble_port_freertos.h"
#include "host/ble_att.h"
#include "host/ble_gap.h"
#include "host/ble_gatt.h"
#include "host/ble_store.h"
#include "host/ble_hs.h"
#include "host/ble_uuid.h"
#include "services/gap/ble_svc_gap.h"
#include "services/gatt/ble_svc_gatt.h"

#include "freertos/FreeRTOS.h"
#include "freertos/queue.h"
#include "freertos/task.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define TAG "aic_nearby"
#define NVS_NS "aic_nearby"
#define RX_CAP AIC_NEARBY_MAX_MESSAGE

static const ble_uuid128_t service_uuid = BLE_UUID128_INIT(
    0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80,
    0x00, 0x40, 0x00, 0x00, 0x01, 0x00, 0xc0, 0xa1);
static const ble_uuid128_t command_uuid = BLE_UUID128_INIT(
    0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80,
    0x00, 0x40, 0x00, 0x00, 0x02, 0x00, 0xc0, 0xa1);
static const ble_uuid128_t response_uuid = BLE_UUID128_INIT(
    0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80,
    0x00, 0x40, 0x00, 0x00, 0x03, 0x00, 0xc0, 0xa1);

static char device_name[65] = "AIC Device";
static char client_type[33] = "device";
static char client_os[65] = "esp32";
static char device_uuid[37];
static aic_nearby_apply_cb_t apply_callback;
static void *apply_ctx;

static uint8_t *rx_buffer;
static size_t rx_size;
static aic_nearby_assembler_t assembler;
static QueueHandle_t work_queue;
static uint16_t response_handle;
static uint16_t response_conn = BLE_HS_CONN_HANDLE_NONE;
static bool response_notify;

static int command_access(uint16_t conn_handle, uint16_t attr_handle,
                          struct ble_gatt_access_ctxt *ctxt, void *arg);
static int response_access(uint16_t conn_handle, uint16_t attr_handle,
                           struct ble_gatt_access_ctxt *ctxt, void *arg);

static const struct ble_gatt_svc_def services[] = {
    {
        .type = BLE_GATT_SVC_TYPE_PRIMARY,
        .uuid = &service_uuid.u,
        .characteristics = (struct ble_gatt_chr_def[]){
            {
                .uuid = &command_uuid.u,
                .access_cb = command_access,
                .flags = BLE_GATT_CHR_F_WRITE | BLE_GATT_CHR_F_WRITE_ENC,
            },
            {
                .uuid = &response_uuid.u,
                // NimBLE 即使纯 Notify 也要求 access_cb 非 NULL；实际读写明确拒绝。
                .access_cb = response_access,
                .val_handle = &response_handle,
                .flags = BLE_GATT_CHR_F_NOTIFY,
            },
            {0},
        },
    },
    {0},
};

static int load_identity(void) {
    /* Hardware identity: UUIDv8 = first 16 bytes of SHA-256(namespace || EFUSE MAC),
     * with RFC 4122 version/variant bits. Full NVS reset therefore restores the
     * same Host identity on this chip, while cloned factory images cannot collide
     * on another chip. No random UUID fallback: an EFUSE failure stays visible. */
    static const char namespace[] = "aic/esp32/device_uuid/v1";
    uint8_t mac[6];
    esp_err_t err = esp_efuse_mac_get_default(mac);
    if (err != ESP_OK) return err;
    aic_sha256_ctx_t hash;
    uint8_t raw[32];
    aic_sha256_init(&hash);
    aic_sha256_update(&hash, (const uint8_t *)namespace, sizeof(namespace) - 1);
    aic_sha256_update(&hash, mac, sizeof(mac));
    aic_sha256_final(&hash, raw);
    raw[6] = (raw[6] & 0x0f) | 0x80;
    raw[8] = (raw[8] & 0x3f) | 0x80;
    char expected[37];
    snprintf(expected, sizeof(expected),
             "%02x%02x%02x%02x-%02x%02x-%02x%02x-%02x%02x-%02x%02x%02x%02x%02x%02x",
             raw[0], raw[1], raw[2], raw[3], raw[4], raw[5], raw[6], raw[7],
             raw[8], raw[9], raw[10], raw[11], raw[12], raw[13], raw[14], raw[15]);

    nvs_handle_t nvs;
    err = nvs_open(NVS_NS, NVS_READWRITE, &nvs);
    if (err != ESP_OK) return err;
    size_t len = sizeof(device_uuid);
    esp_err_t read_err = nvs_get_str(nvs, "uuid", device_uuid, &len);
    if (read_err != ESP_OK || len != sizeof(device_uuid) || strcmp(device_uuid, expected) != 0) {
        snprintf(device_uuid, sizeof(device_uuid), "%s", expected);
        err = nvs_set_str(nvs, "uuid", device_uuid);
        if (err == ESP_OK) err = nvs_commit(nvs);
    }
    nvs_close(nvs);
    return err;
}

static cJSON *json_string(cJSON *object, const char *key) {
    cJSON *item = cJSON_GetObjectItemCaseSensitive(object, key);
    return cJSON_IsString(item) ? item : NULL;
}

static cJSON *handle_message(const uint8_t *data, size_t len) {
    cJSON *root = cJSON_ParseWithLength((const char *)data, len);
    if (!root) return NULL;
    cJSON *op = json_string(root, "op");
    cJSON *response = cJSON_CreateObject();
    if (!op || !response) { cJSON_Delete(root); cJSON_Delete(response); return NULL; }
    cJSON_AddStringToObject(response, "protocol", AIC_NEARBY_PROTOCOL);

    if (strcmp(op->valuestring, "hello") == 0) {
        cJSON_AddStringToObject(response, "device_uuid", device_uuid);
        cJSON_AddStringToObject(response, "client_name", device_name);
        cJSON_AddStringToObject(response, "client_type", client_type);
        cJSON_AddStringToObject(response, "client_os", client_os);
    } else if (strcmp(op->valuestring, "apply") == 0) {
        cJSON *server = json_string(root, "server_origin");
        cJSON *credential = json_string(root, "credential");
        cJSON *parent = json_string(root, "parent_host_id");
        cJSON *network = cJSON_GetObjectItemCaseSensitive(root, "network");
        cJSON *ssid = cJSON_IsObject(network) ? json_string(network, "ssid") : NULL;
        cJSON *password = cJSON_IsObject(network) ? json_string(network, "password") : NULL;
        aic_nearby_apply_t configuration = {
            .server_origin = server ? server->valuestring : "",
            .credential = credential ? credential->valuestring : "",
            .parent_host_id = parent ? parent->valuestring : "",
            .wifi_ssid = ssid ? ssid->valuestring : "",
            .wifi_password = password ? password->valuestring : "",
        };
        int ok = apply_callback ? apply_callback(apply_ctx, &configuration) : 0;
        cJSON_AddBoolToObject(response, "ok", ok == 0);
        if (ok != 0) cJSON_AddStringToObject(response, "error", "device configuration storage failed");
    } else if (strcmp(op->valuestring, "relay") == 0) {
        /* ESP currently provisions as a direct NATS host. Outer response keeps
         * AIC_NEARBY_PROTOCOL in "protocol" and nests the tool protocol.Response
         * under "response" (its inner protocol is AIC_PROTOCOL_NAME / ToolProtocol). */
        cJSON *request = cJSON_GetObjectItemCaseSensitive(root, "nats_request");
        cJSON *tool = cJSON_IsObject(request) ? cJSON_GetObjectItemCaseSensitive(request, "request") : NULL;
        cJSON *id = cJSON_IsObject(tool) ? json_string(tool, "request_id") : NULL;
        cJSON *tool_resp = cJSON_CreateObject();
        if (tool_resp) {
            cJSON_AddStringToObject(tool_resp, "protocol", AIC_PROTOCOL_NAME);
            cJSON_AddStringToObject(tool_resp, "request_id", id ? id->valuestring : "");
            cJSON *fault = cJSON_CreateObject();
            if (fault) {
                cJSON_AddStringToObject(fault, "code", "unsupported");
                cJSON_AddStringToObject(fault, "message", "ESP attached execution is not configured");
                cJSON_AddItemToObject(tool_resp, "error", fault);
            }
            cJSON_AddItemToObject(response, "response", tool_resp);
        }
    } else {
        cJSON_AddBoolToObject(response, "ok", 0);
        cJSON_AddStringToObject(response, "error", "unknown nearby operation");
    }
    cJSON_Delete(root);
    return response;
}

static void notify_message(uint16_t conn, uint16_t id, const char *message, size_t len) {
    if (!response_notify || response_conn != conn || len == 0 || len > AIC_NEARBY_MAX_MESSAGE) return;
    int mtu = ble_att_mtu(conn);
    size_t packet_cap = mtu > 23 ? (size_t)mtu - 3 : 20;
    if (packet_cap > 512) packet_cap = 512;
    size_t offset = 0;
    while (offset < len) {
        size_t payload = packet_cap - AIC_NEARBY_FRAME_HEADER;
        if (payload > len - offset) payload = len - offset;
        uint8_t packet[520];
        size_t packet_len = 0;
        if (!aic_nearby_frame_encode(id, offset, len, (const uint8_t *)message + offset,
                                     payload, packet, sizeof(packet), &packet_len)) return;
        struct os_mbuf *om = ble_hs_mbuf_from_flat(packet, packet_len);
        if (!om) return;
        int rc = ble_gatts_notify_custom(conn, response_handle, om);
        if (rc != 0) return;
        offset += payload;
    }
}

static void nearby_worker(void *arg) {
    uint16_t message_id;
    (void)arg;
    while (1) {
        if (xQueueReceive(work_queue, &message_id, portMAX_DELAY) != pdTRUE) continue;
        cJSON *response = handle_message(rx_buffer, rx_size);
        if (response) {
            char *encoded = cJSON_PrintUnformatted(response);
            if (encoded) {
                notify_message(response_conn, message_id, encoded, strlen(encoded));
                cJSON_free(encoded);
            }
            cJSON_Delete(response);
        }
        aic_nearby_assembler_reset(&assembler);
        rx_size = 0;
    }
}

static int command_access(uint16_t conn_handle, uint16_t attr_handle,
                          struct ble_gatt_access_ctxt *ctxt, void *arg) {
    (void)attr_handle; (void)arg;
    if (ctxt->op != BLE_GATT_ACCESS_OP_WRITE_CHR) return BLE_ATT_ERR_UNLIKELY;
    size_t len = OS_MBUF_PKTLEN(ctxt->om);
    if (len > 512 || !rx_buffer) return BLE_ATT_ERR_INVALID_ATTR_VALUE_LEN;
    uint8_t packet[520];
    if (os_mbuf_copydata(ctxt->om, 0, len, packet) != 0) return BLE_ATT_ERR_UNLIKELY;
    aic_nearby_frame_t frame;
    if (!aic_nearby_frame_decode(packet, len, &frame)) return BLE_ATT_ERR_INVALID_ATTR_VALUE_LEN;
    int status = aic_nearby_assembler_push(&assembler, &frame);
    if (status < 0) return BLE_ATT_ERR_INVALID_ATTR_VALUE_LEN;
    if (status == 1) {
        rx_size = frame.total;
        uint16_t id = frame.message_id;
        if (xQueueSend(work_queue, &id, 0) != pdTRUE) return BLE_ATT_ERR_UNLIKELY;
    }
    return 0;
}

static int response_access(uint16_t conn_handle, uint16_t attr_handle,
                           struct ble_gatt_access_ctxt *ctxt, void *arg) {
    (void)conn_handle; (void)attr_handle; (void)ctxt; (void)arg;
    return BLE_ATT_ERR_REQ_NOT_SUPPORTED;
}

static int gap_event(struct ble_gap_event *event, void *arg) {
    (void)arg;
    switch (event->type) {
    case BLE_GAP_EVENT_CONNECT:
        ESP_LOGI(TAG, "BLE connect status=%d conn_handle=%d", event->connect.status, event->connect.conn_handle);
        if (event->connect.status == 0) {
            /* As peripheral, explicitly send a Security Request on every connection.
             * The first encrypted write can trigger initial pairing, but a bonded
             * reconnect may otherwise leave CoreBluetooth waiting in Write(). */
            int rc = ble_gap_security_initiate(event->connect.conn_handle);
            ESP_LOGI(TAG, "BLE security request rc=%d", rc);
            if (rc != 0 && rc != BLE_HS_EALREADY) {
                ESP_LOGW(TAG, "BLE security initiation failed: %d", rc);
            }
        } else {
            ble_gap_adv_start(BLE_OWN_ADDR_PUBLIC, NULL, BLE_HS_FOREVER,
                              &(struct ble_gap_adv_params){.conn_mode = BLE_GAP_CONN_MODE_UND,
                                                           .disc_mode = BLE_GAP_DISC_MODE_GEN}, gap_event, NULL);
        }
        break;
    case BLE_GAP_EVENT_ENC_CHANGE: {
        struct ble_gap_conn_desc desc;
        int encrypted = 0;
        if (ble_gap_conn_find(event->enc_change.conn_handle, &desc) == 0) {
            encrypted = desc.sec_state.encrypted;
        }
        ESP_LOGI(TAG, "BLE encryption change status=%d encrypted=%d", event->enc_change.status, encrypted);
        break;
    }
    case BLE_GAP_EVENT_REPEAT_PAIRING: {
        /* A central may have forgotten its bond while this peripheral still has
         * the old one. Retry only when the new link keeps bonding and does not
         * downgrade key size, authentication, or Secure Connections. */
        struct ble_gap_repeat_pairing *rp = &event->repeat_pairing;
        if (!rp->new_bonding || rp->new_key_size < rp->cur_key_size ||
            (rp->cur_authenticated && !rp->new_authenticated) ||
            (rp->cur_sc && !rp->new_sc)) {
            ESP_LOGW(TAG, "BLE repeat pairing rejected: security downgrade");
            return BLE_GAP_REPEAT_PAIRING_IGNORE;
        }
        struct ble_gap_conn_desc desc;
        if (ble_gap_conn_find(rp->conn_handle, &desc) != 0 ||
            ble_store_util_delete_peer(&desc.peer_id_addr) != 0) {
            ESP_LOGW(TAG, "BLE repeat pairing old bond removal failed");
            return BLE_GAP_REPEAT_PAIRING_IGNORE;
        }
        ESP_LOGW(TAG, "BLE repeat pairing replacing stale bond");
        return BLE_GAP_REPEAT_PAIRING_RETRY;
    }
    case BLE_GAP_EVENT_DISCONNECT:
        ESP_LOGI(TAG, "BLE disconnect reason=%d", event->disconnect.reason);
        response_conn = BLE_HS_CONN_HANDLE_NONE;
        response_notify = false;
        aic_nearby_assembler_reset(&assembler);
        ble_gap_adv_start(BLE_OWN_ADDR_PUBLIC, NULL, BLE_HS_FOREVER,
                          &(struct ble_gap_adv_params){.conn_mode = BLE_GAP_CONN_MODE_UND,
                                                       .disc_mode = BLE_GAP_DISC_MODE_GEN}, gap_event, NULL);
        break;
    case BLE_GAP_EVENT_SUBSCRIBE:
        if (event->subscribe.attr_handle == response_handle) {
            response_conn = event->subscribe.conn_handle;
            response_notify = event->subscribe.cur_notify;
        }
        break;
    default:
        break;
    }
    return 0;
}

static void advertise(void) {
    /* Legacy AD 主广播最多 31 字节：flags(3) + UUID128(18) + 完整名称会超限。
     * 名称放 Scan Response，主广播保留服务过滤所需 UUID；否则 "AIC ESP32"
     * 总计 32 字节，set_fields 失败后设备完全不会进入可发现状态。 */
    struct ble_hs_adv_fields fields = {0};
    fields.flags = BLE_HS_ADV_F_DISC_GEN | BLE_HS_ADV_F_BREDR_UNSUP;
    fields.uuids128 = (ble_uuid128_t *)&service_uuid;
    fields.num_uuids128 = 1;
    fields.uuids128_is_complete = 1;
    struct ble_hs_adv_fields response_fields = {0};
    response_fields.name = (uint8_t *)device_name;
    response_fields.name_len = strlen(device_name);
    response_fields.name_is_complete = 1;
    int rc = ble_gap_adv_set_fields(&fields);
    if (rc == 0) rc = ble_gap_adv_rsp_set_fields(&response_fields);
    struct ble_gap_adv_params params = {
        .conn_mode = BLE_GAP_CONN_MODE_UND,
        .disc_mode = BLE_GAP_DISC_MODE_GEN,
    };
    if (rc == 0) rc = ble_gap_adv_start(BLE_OWN_ADDR_PUBLIC, NULL, BLE_HS_FOREVER, &params, gap_event, NULL);
    if (rc != 0) ESP_LOGE(TAG, "nearby BLE advertising failed: %d", rc);
}

static void on_sync(void) {
    ble_hs_id_infer_auto(0, &(uint8_t){0});
    advertise();
}

static void on_reset(int reason) {
    ESP_LOGW(TAG, "NimBLE reset: %d", reason);
}

static void host_task(void *param) {
    nimble_port_run();
    nimble_port_freertos_deinit();
}

const char *aic_nearby_config_device_uuid(void) {
    return device_uuid;
}

void aic_nearby_config_status(aic_nearby_status_t *status) {
    if (!status) return;
    status->advertising = ble_gap_adv_active();
    status->connected = response_conn != BLE_HS_CONN_HANDLE_NONE;
    status->notifying = response_notify;
}

int aic_nearby_config_start(const aic_nearby_config_t *config) {
    if (!config || work_queue) return ESP_ERR_INVALID_STATE;
    snprintf(device_name, sizeof(device_name), "%s", config->device_name ? config->device_name : "AIC Device");
    snprintf(client_type, sizeof(client_type), "%s", config->client_type ? config->client_type : "device");
    snprintf(client_os, sizeof(client_os), "%s", config->client_os ? config->client_os : "esp32");
    apply_callback = config->on_apply;
    apply_ctx = config->ctx;
    esp_err_t err = load_identity();
    if (err != ESP_OK) {
        ESP_LOGE(TAG, "nearby identity load failed: %s", esp_err_to_name(err));
        return err;
    }
    rx_buffer = heap_caps_malloc(RX_CAP, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT);
    if (!rx_buffer) rx_buffer = malloc(RX_CAP);
    if (!rx_buffer) return ESP_ERR_NO_MEM;
    aic_nearby_assembler_init(&assembler, rx_buffer, RX_CAP);
    work_queue = xQueueCreate(1, sizeof(uint16_t));
    if (!work_queue) return ESP_ERR_NO_MEM;
    if (xTaskCreate(nearby_worker, "nearby_cfg", 6144, NULL, 5, NULL) != pdPASS) return ESP_ERR_NO_MEM;

    // 当前 IDF 的 nimble_port_init 已串联 controller init/enable、HCI 与 host
    // 初始化；外层再调 esp_bt_controller_* 或 esp_nimble_hci_init 都是重复初始化。
    err = nimble_port_init();
    if (err != ESP_OK) {
        ESP_LOGE(TAG, "NimBLE port init failed: %s", esp_err_to_name(err));
        return err;
    }
    ble_hs_cfg.sync_cb = on_sync;
    ble_hs_cfg.reset_cb = on_reset;
    ble_hs_cfg.sm_bonding = 1;
    ble_hs_cfg.sm_mitm = 0;
    ble_hs_cfg.sm_sc = 1;
    ble_hs_cfg.sm_io_cap = BLE_HS_IO_NO_INPUT_OUTPUT;
    ble_hs_cfg.sm_our_key_dist = BLE_SM_PAIR_KEY_DIST_ENC | BLE_SM_PAIR_KEY_DIST_ID;
    ble_hs_cfg.sm_their_key_dist = BLE_SM_PAIR_KEY_DIST_ENC | BLE_SM_PAIR_KEY_DIST_ID;
    /* 必须注册 store_status_cb：默认 NULL 时 NimBLE ble_store_status 在满表/容量检查
     * 返回 BLE_HS_ENOTSUP，新中心配对在第一包就被拒（Pairing Failed Unspecified），
     * 而已有 bond 中心走 repeat pairing 先删旧 bond 不受影响。ble_store_util_status_rr
     * 让 NimBLE 在 overflow 时按 round-robin 清理最旧 bond，与官方示例一致。 */
    ble_hs_cfg.store_status_cb = ble_store_util_status_rr;
    ble_svc_gap_init();
    ble_svc_gatt_init();
    ble_svc_gap_device_name_set(device_name);
    int rc = ble_gatts_count_cfg(services);
    if (rc != 0) {
        ESP_LOGE(TAG, "nearby GATT count config failed: %d", rc);
        return ESP_FAIL;
    }
    rc = ble_gatts_add_svcs(services);
    if (rc != 0) {
        ESP_LOGE(TAG, "nearby GATT add services failed: %d", rc);
        return ESP_FAIL;
    }
    nimble_port_freertos_init(host_task);
    return ESP_OK;
}
