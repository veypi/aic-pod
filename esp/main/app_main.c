#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#include "freertos/FreeRTOS.h"
#include "freertos/queue.h"
#include "freertos/task.h"
#include "freertos/semphr.h"
#include "freertos/idf_additions.h"
#include "freertos/event_groups.h"

#include "nvs.h"
#include "nvs_flash.h"
#include "esp_log.h"
#include "esp_event.h"
#include "esp_netif.h"
#include "esp_wifi.h"
#include "esp_system.h"
#include "esp_timer.h"
#include "esp_heap_caps.h"
#include "esp_chip_info.h"
#include "esp_app_desc.h"
#include "esp_flash.h"
#include "esp_console.h"
#include "esp_codec_dev.h"

#include "bsp/smartring_plus.h"
#include "aic_client.h"
#include "aic_realtime.h"
#include "aic_creds.h"
#include "aic_nearby_config.h"

#include "ui.h"
#include "audio_io.h"
#include "agent_avatar.h"

static const char *TAG = "aic_fw";

#define NVS_NS "aic_cfg"
#define EVT_GOT_IP (1u << 0)
#define EVT_NET_READY_START (1u << 1)

static EventGroupHandle_t g_evt;
static nvs_handle_t g_nvs;

static aic_client_handle_t g_client;
static aic_realtime_handle_t g_rt;

static char g_ip_str[48] = "0.0.0.0";
static char g_wifi_ssid[64] = "";
static char g_server_url[1024] = "";
static char g_credential[4096] = "";
static char g_rt_model[128] = "qwen3.8-omni-flash-realtime";
static char g_rt_agent[64] = "aic";
static char g_voice_id[48] = "";

/* Product UX state (NVS writes are flushed ONLY by internal-stack housekeeping_task) */
static volatile int g_user_bright = 80;
static int s_applied_bright = 80;
static volatile int64_t s_last_active_ms = 0;
static volatile bool g_conv_mode = false;           /* standby until user presses the talk button */
static volatile int64_t s_last_user_input_ms = 0;   /* last real user speech input time */

#define CONV_IDLE_TIMEOUT_MS (5LL * 60LL * 1000LL) /* 5 min without user speech input -> exit */
static volatile bool s_nv_vol_dirty = false;
static volatile bool s_nv_bright_dirty = false;
static volatile bool s_nv_agent_dirty = false;
static volatile int64_t s_nv_dirty_ms = 0;
static volatile bool s_shutdown_req = false;
static volatile int64_t s_nearby_reboot_at_ms = 0;
static QueueHandle_t s_agent_q = NULL;
static aic_agent_item_t s_agents[16];
static int s_agent_count = 0;
static int s_agent_idx = 0;
static bool s_list_prewarm_requested = false;

static void schedule_reboot(void) {
    printf("saved; rebooting to apply configuration...\n");
    fflush(stdout);
    vTaskDelay(pdMS_TO_TICKS(400));
    esp_restart();
}

static int nearby_apply(void *ctx, const aic_nearby_apply_t *configuration) {
    (void)ctx;
    if (!configuration || strlen(configuration->server_origin) >= sizeof(g_server_url) ||
        strlen(configuration->credential) >= sizeof(g_credential) ||
        strlen(configuration->wifi_ssid) >= 32 || strlen(configuration->wifi_password) > 63 ||
        strlen(configuration->parent_host_id) > 36) {
        ESP_LOGW(TAG, "nearby apply rejected: invalid field length");
        return -1;
    }
    if (configuration->credential[0]) {
        char credential_storage[2048];
        aic_creds_t parsed;
        if (!aic_creds_parse(configuration->credential, &parsed, credential_storage, sizeof(credential_storage))) {
            ESP_LOGW(TAG, "nearby apply rejected: credential parse failed");
            return -1;
        }
        snprintf(g_server_url, sizeof(g_server_url), "%s", configuration->server_origin);
        snprintf(g_credential, sizeof(g_credential), "%s", configuration->credential);
        esp_err_t err = nvs_set_str(g_nvs, "server_url", g_server_url);
        if (err == ESP_OK) err = nvs_set_str(g_nvs, "cred", g_credential);
        if (err != ESP_OK) {
            ESP_LOGE(TAG, "nearby apply NVS write failed: %s", esp_err_to_name(err));
            return -1;
        }
        nvs_erase_key(g_nvs, "parent_id");
    } else if (configuration->parent_host_id[0]) {
        /* ESP attached execution is not implemented: fail before erasing a working direct credential. */
        ESP_LOGW(TAG, "nearby apply rejected: attached mode is unsupported");
        return -1;
    } else {
        ESP_LOGW(TAG, "nearby apply rejected: direct credential is empty");
        return -1;
    }
    if (configuration->wifi_ssid[0]) {
        snprintf(g_wifi_ssid, sizeof(g_wifi_ssid), "%s", configuration->wifi_ssid);
        esp_err_t err = nvs_set_str(g_nvs, "wifi_ssid", configuration->wifi_ssid);
        if (err == ESP_OK) err = nvs_set_str(g_nvs, "wifi_pass", configuration->wifi_password);
        if (err != ESP_OK) {
            ESP_LOGE(TAG, "nearby apply Wi-Fi NVS write failed: %s", esp_err_to_name(err));
            return -1;
        }
    }
    esp_err_t err = nvs_commit(g_nvs);
    if (err != ESP_OK) {
        ESP_LOGE(TAG, "nearby apply NVS commit failed: %s", esp_err_to_name(err));
        return -1;
    }
    /* Let the existing housekeeping task reboot after the final BLE response drains.
     * A separate 2 KiB reboot task can fail when BLE + realtime occupy internal RAM. */
    s_nearby_reboot_at_ms = esp_timer_get_time() / 1000LL + 2000;
    return 0;
}

/* ---- serial REPL provisioning commands ---- */

static int cmd_set_wifi(int argc, char **argv) {
    if (argc != 3) {
        printf("usage: set_wifi <ssid> <password>\n");
        return 1;
    }
    if (strlen(argv[1]) >= 32 || strlen(argv[2]) > 63) {
        printf("ssid must be <32 chars and password <=63 chars\n");
        return 1;
    }
    nvs_set_str(g_nvs, "wifi_ssid", argv[1]);
    nvs_set_str(g_nvs, "wifi_pass", argv[2]);
    nvs_commit(g_nvs);
    schedule_reboot();
    return 0;
}

static int cmd_set_server(int argc, char **argv) {
    if (argc != 2) { printf("usage: set_server <url>\n"); return 1; }
    nvs_set_str(g_nvs, "server_url", argv[1]);
    nvs_commit(g_nvs);
    schedule_reboot();
    return 0;
}

static int cmd_set_key(int argc, char **argv) {
    if (argc != 2) { printf("usage: set_key <host_id>.<jwt>.<client_secret>\n"); return 1; }
    nvs_set_str(g_nvs, "cred", argv[1]);
    nvs_commit(g_nvs);
    schedule_reboot();
    return 0;
}

static int cmd_set_rt_model(int argc, char **argv) {
    if (argc != 2) { printf("usage: set_rt_model <kind=realtime custom_id>\n"); return 1; }
    nvs_set_str(g_nvs, "rt_model", argv[1]);
    nvs_commit(g_nvs);
    schedule_reboot();
    return 0;
}

static int cmd_set_rt_agent(int argc, char **argv) {
    if (argc != 2) { printf("usage: set_rt_agent <agent_id> (default core agent: aic)\n"); return 1; }
    nvs_set_str(g_nvs, "rt_agent", argv[1]);
    nvs_commit(g_nvs);
    schedule_reboot();
    return 0;
}

static int cmd_set_voice(int argc, char **argv) {
    if (argc != 2) { printf("usage: set_voice <voice_id> (alibaba omni default: Tina)\n"); return 1; }
    nvs_set_str(g_nvs, "voice_id", argv[1]);
    nvs_commit(g_nvs);
    schedule_reboot();
    return 0;
}

static int cmd_show_cfg(int argc, char **argv) {
    (void)argc; (void)argv;
    printf("ssid       : %s\n", g_wifi_ssid);
    printf("ip         : %s\n", g_ip_str);
    printf("server_url : %s\n", g_server_url);
    printf("credential : %s\n", g_credential[0] ? "set (redacted)" : "not set");
    printf("rt_model   : %s\n", g_rt_model);
    printf("rt_agent   : %s\n", g_rt_agent);
    printf("voice      : %s\n", g_voice_id[0] ? g_voice_id : "(default)");
    printf("nats_state : %d, rt_state : %d\n", (int)aic_client_state(g_client), (int)aic_realtime_state(g_rt));
    aic_nearby_status_t nearby_status;
    aic_nearby_config_status(&nearby_status);
    printf("device_uuid: %s\n", aic_nearby_config_device_uuid());
    printf("nearby     : advertising=%d connected=%d notifying=%d\n",
           nearby_status.advertising, nearby_status.connected, nearby_status.notifying);
    return 0;
}

static int cmd_clear_cfg(int argc, char **argv) {
    (void)argc; (void)argv;
    nvs_erase_all(g_nvs);
    nvs_commit(g_nvs);
    nvs_handle_t nearby_nvs;
    if (nvs_open("aic_nearby", NVS_READWRITE, &nearby_nvs) == ESP_OK) {
        nvs_erase_all(nearby_nvs);
        nvs_commit(nearby_nvs);
        nvs_close(nearby_nvs);
    }
    schedule_reboot();
    return 0;
}

static int cmd_reboot(int argc, char **argv) {
    (void)argc; (void)argv;
    schedule_reboot();
    return 0;
}

static void ui_action_handler(ui_action_t act, int arg, void *user);

/* Debug/automation hook into the exact same action handler used by touch gestures. */
static int cmd_swipe(int argc, char **argv) {
    if (argc != 2) {
        printf("usage: swipe <l|r|tap|vu_l|vd_l|vu_r|vd_r>\n");
        return 1;
    }
    if (strcmp(argv[1], "l") == 0) ui_action_handler(UI_ACT_AGENT_NEXT, 0, NULL);
    else if (strcmp(argv[1], "r") == 0) ui_action_handler(UI_ACT_AGENT_PREV, 0, NULL);
    else if (strcmp(argv[1], "tap") == 0) ui_action_handler(UI_ACT_TAP, 0, NULL);
    else if (strcmp(argv[1], "vu_l") == 0) ui_action_handler(UI_ACT_VOLUME_STEP, 10, NULL);
    else if (strcmp(argv[1], "vd_l") == 0) ui_action_handler(UI_ACT_VOLUME_STEP, -10, NULL);
    else if (strcmp(argv[1], "vu_r") == 0) ui_action_handler(UI_ACT_BRIGHT_STEP, 15, NULL);
    else if (strcmp(argv[1], "vd_r") == 0) ui_action_handler(UI_ACT_BRIGHT_STEP, -15, NULL);
    else { printf("unknown swipe key\n"); return 2; }
    printf("ui action dispatched: %s\n", argv[1]);
    return 0;
}

static void start_console_repl(void) {
    esp_console_repl_t *repl = NULL;
    esp_console_repl_config_t repl_cfg = ESP_CONSOLE_REPL_CONFIG_DEFAULT();
    repl_cfg.prompt = "aic> ";
    repl_cfg.task_stack_size = 8192;
    repl_cfg.max_cmdline_length = 4096;
    esp_console_dev_usb_serial_jtag_config_t dev_cfg = ESP_CONSOLE_DEV_USB_SERIAL_JTAG_CONFIG_DEFAULT();

    ESP_ERROR_CHECK(esp_console_new_repl_usb_serial_jtag(&dev_cfg, &repl_cfg, &repl));

    const esp_console_cmd_t cmds[] = {
        {.command = "set_wifi", .help = "set_wifi <ssid> <password>", .func = cmd_set_wifi},
        {.command = "set_server", .help = "set_server <url>", .func = cmd_set_server},
        {.command = "set_key", .help = "set_key <composite_credential>", .func = cmd_set_key},
        {.command = "set_rt_model", .help = "set_rt_model <realtime model custom_id>", .func = cmd_set_rt_model},
        {.command = "set_rt_agent", .help = "set_rt_agent <agent_id> (default aic)", .func = cmd_set_rt_agent},
        {.command = "set_voice", .help = "set_voice <voice_id>", .func = cmd_set_voice},
        {.command = "show_cfg", .help = "show current config and states", .func = cmd_show_cfg},
        {.command = "clear_cfg", .help = "erase aic_cfg NVS namespace and reboot", .func = cmd_clear_cfg},
        {.command = "reboot", .help = "restart device", .func = cmd_reboot},
        {.command = "swipe", .help = "swipe <l|r|tap|vu_l|vd_l|vu_r|vd_r> simulate UI gesture", .func = cmd_swipe},
    };
    for (size_t i = 0; i < sizeof(cmds) / sizeof(cmds[0]); i++) {
        ESP_ERROR_CHECK(esp_console_cmd_register(&cmds[i]));
    }
    ESP_ERROR_CHECK(esp_console_start_repl(repl));
}

/* ---- Wi-Fi STA ---- */

static void wifi_event_cb(void *arg, esp_event_base_t base, int32_t id, void *data) {
    (void)arg;
    if (base == WIFI_EVENT && id == WIFI_EVENT_STA_START) {
        if (g_wifi_ssid[0]) esp_wifi_connect();
    } else if (base == WIFI_EVENT && id == WIFI_EVENT_STA_DISCONNECTED) {
        snprintf(g_ip_str, sizeof(g_ip_str), "0.0.0.0");
        xEventGroupClearBits(g_evt, EVT_GOT_IP);
        if (g_wifi_ssid[0]) esp_wifi_connect();
    } else if (base == IP_EVENT && id == IP_EVENT_STA_GOT_IP) {
        ip_event_got_ip_t *e = (ip_event_got_ip_t *)data;
        snprintf(g_ip_str, sizeof(g_ip_str), IPSTR, IP2STR(&e->ip_info.ip));
        ESP_LOGI(TAG, "got IP: %s", g_ip_str);
        xEventGroupSetBits(g_evt, EVT_GOT_IP | EVT_NET_READY_START);
    }
}

static void wifi_init_sta(void) {
    ESP_ERROR_CHECK(esp_netif_init());
    ESP_ERROR_CHECK(esp_event_loop_create_default());
    esp_netif_create_default_wifi_sta();

    wifi_init_config_t cfg = WIFI_INIT_CONFIG_DEFAULT();
    ESP_ERROR_CHECK(esp_wifi_init(&cfg));
    ESP_ERROR_CHECK(esp_event_handler_instance_register(WIFI_EVENT, ESP_EVENT_ANY_ID, &wifi_event_cb, NULL, NULL));
    ESP_ERROR_CHECK(esp_event_handler_instance_register(IP_EVENT, IP_EVENT_STA_GOT_IP, &wifi_event_cb, NULL, NULL));
    ESP_ERROR_CHECK(esp_wifi_set_storage(WIFI_STORAGE_RAM));
    ESP_ERROR_CHECK(esp_wifi_set_mode(WIFI_MODE_STA));
    if (g_wifi_ssid[0]) {
        wifi_config_t wc = {0};
        snprintf((char *)wc.sta.ssid, sizeof(wc.sta.ssid), "%.31s", g_wifi_ssid);
        size_t pass_len = sizeof(wc.sta.password) - 1;
        nvs_get_str(g_nvs, "wifi_pass", (char *)wc.sta.password, &pass_len);
        ESP_ERROR_CHECK(esp_wifi_set_config(WIFI_IF_STA, &wc));
    }
    ESP_ERROR_CHECK(esp_wifi_start());
}

/* ---- UI helpers ---- */

static bool device_is_configured(void) {
    return g_server_url[0] && g_credential[0];
}

static void show_setup_guide(void) {
    ui_set_phase(UI_PHASE_IDLE);
    ui_set_status("请打开 ivec.ai\n设备页添加并连接");
}

static void mark_user_active(void) {
    s_last_active_ms = esp_timer_get_time() / 1000LL;
    if (s_applied_bright != g_user_bright) {
        s_applied_bright = g_user_bright;
        bsp_display_backlight_set((uint8_t)g_user_bright);
    }
    if (ui_current_view() != UI_VIEW_MAIN) ui_show_view(UI_VIEW_MAIN);
}

static void update_idle_voice_ui(void) {
    bool m = g_rt && aic_realtime_is_mic_muted(g_rt);
    ui_set_phase(m ? UI_PHASE_MUTED : UI_PHASE_IDLE);
    ui_set_status(m ? "已静音" : "请说话");
}

static void enter_conversation(void) {
    int64_t now = esp_timer_get_time() / 1000LL;
    s_last_active_ms = now;
    s_last_user_input_ms = now;
    g_conv_mode = true;
    ui_set_conversation_active(true);
    if (ui_current_view() != UI_VIEW_MAIN) ui_show_view(UI_VIEW_MAIN);
    ui_set_phase(UI_PHASE_BOOT);
    ui_set_status("正在准备语音…");
    if (g_rt) aic_realtime_set_conversation_enabled(g_rt, true);
}

static void exit_conversation(const char *toast_text) {
    g_conv_mode = false;
    if (g_rt) aic_realtime_set_conversation_enabled(g_rt, false);
    ui_set_phase(UI_PHASE_IDLE);
    ui_set_status("点下方按钮开始对话");
    if (toast_text) ui_show_toast(toast_text, 0x94A3B8);
}

/* Runs on LVGL worker task (recursive lock): NO NVS writes and NO blocking network here. */
static void ui_action_handler(ui_action_t act, int arg, void *user) {
    (void)user;
    switch (act) {
        case UI_ACT_USER_ACTIVE:
            mark_user_active();
            break;
        case UI_ACT_TAP:
            /* 现在仅由底部「开始/结束对话」按钮发出；全屏背景轻点不会走到这里。 */
            mark_user_active();
            if (!device_is_configured()) {
                show_setup_guide();
                break;
            }
            if (!g_conv_mode) enter_conversation();
            else exit_conversation("已退出对话");
            break;
        case UI_ACT_VOLUME_STEP: {
            int vol = audio_io_get_volume() + arg;
            if (vol < 0) vol = 0;
            if (vol > 100) vol = 100;
            mark_user_active();
            audio_io_set_volume(vol);
            s_nv_vol_dirty = true;
            s_nv_dirty_ms = esp_timer_get_time() / 1000LL;
            ui_show_meter("音量", vol, 0x22D3EE);
            break;
        }
        case UI_ACT_BRIGHT_STEP: {
            int b = g_user_bright + arg;
            if (b < 10) b = 10;
            if (b > 100) b = 100;
            g_user_bright = b;
            s_nv_bright_dirty = true;
            s_nv_dirty_ms = esp_timer_get_time() / 1000LL;
            mark_user_active();
            ui_show_meter("亮度", b, 0xF59E0B);
            break;
        }
        case UI_ACT_AGENT_NEXT:
        case UI_ACT_AGENT_PREV: {
            mark_user_active();
            int step = (act == UI_ACT_AGENT_NEXT) ? 1 : -1;
            if (s_agent_q) xQueueSend(s_agent_q, &step, 0);
            break;
        }
        case UI_ACT_SHUTDOWN_HOLD:
            ui_show_toast("正在关机…", 0xFB7185);
            s_shutdown_req = true;
            break;
        default:
            break;
    }
}

static void derive_http_origin(const char *server_url, char *out, size_t cap) {
    char tmp[1024];
    size_t n = strlen(server_url);
    while (n > 0 && server_url[n - 1] == '/') n--;
    if (n >= sizeof(tmp)) n = sizeof(tmp) - 1;
    memcpy(tmp, server_url, n);
    tmp[n] = '\0';
    if (strncmp(tmp, "http://", 7) == 0 || strncmp(tmp, "https://", 8) == 0) {
        snprintf(out, cap, "%s", tmp);
    } else {
        snprintf(out, cap, "https://%s", tmp);
    }
}

static bool get_auth_token_copy(char *out, size_t cap) {
    if (!out || cap == 0 || !g_credential[0]) return false;
    out[0] = '\0';
    char *cb = malloc(4096);
    if (!cb) return false;
    aic_creds_t dc;
    bool ok = aic_creds_parse(g_credential, &dc, cb, 4096) != 0;
    if (ok) snprintf(out, cap, "%s", dc.auth_token);
    free(cb);
    return ok;
}

/* ---- PSRAM avatar cache + background pre-cache worker ---- */

#define AV_CACHE_SLOTS 16
typedef struct {
    char agent_id[64];
    char ico_key[256]; /* versioned ico URL from list; change of URL invalidates cache */
    uint16_t *px;
    bool ready;
} av_slot_t;

static av_slot_t s_av_slots[AV_CACHE_SLOTS];
static SemaphoreHandle_t s_av_mux = NULL;
static char s_av_prio_id[64] = "";
static uint32_t s_av_req_gen = 0;
static TaskHandle_t s_avatar_th = NULL;
static void maybe_start_avatar_impl(bool ip_ok);

static bool get_list_item_copy(const char *agent_id, aic_agent_item_t *out) {
    bool ok = false;
    xSemaphoreTake(s_av_mux, portMAX_DELAY);
    for (int i = 0; i < s_agent_count; i++) {
        if (strcmp(s_agents[i].id, agent_id) == 0) {
            *out = s_agents[i];
            ok = true;
            break;
        }
    }
    xSemaphoreGive(s_av_mux);
    return ok;
}

static bool slot_fresh_locked(const av_slot_t *s, const char *agent_id, const char *ico_key) {
    if (!s->ready || !s->px || strcmp(s->agent_id, agent_id) != 0) return false;
    if (ico_key && ico_key[0]) return strcmp(s->ico_key, ico_key) == 0;
    return true;
}

/* Apply immediately from PSRAM cache if fresh (and list ico version matches). Returns true on hit. */
static bool apply_cached_avatar(const char *agent_id, const char *disp_name) {
    aic_agent_item_t it;
    bool has_item = get_list_item_copy(agent_id, &it);
    bool hit = false;
    xSemaphoreTake(s_av_mux, portMAX_DELAY);
    for (int i = 0; i < AV_CACHE_SLOTS; i++) {
        if (slot_fresh_locked(&s_av_slots[i], agent_id, has_item ? it.ico : NULL)) {
            ui_set_agent(disp_name, s_av_slots[i].px);
            hit = true;
            break;
        }
    }
    xSemaphoreGive(s_av_mux);
    if (hit) ESP_LOGI(TAG, "avatar served instantly from PSRAM cache: %s", agent_id);
    return hit;
}

static void store_cache_slot(const char *agent_id, const char *ico_key, const uint16_t *px) {
    xSemaphoreTake(s_av_mux, portMAX_DELAY);
    int target = -1, empty = -1;
    for (int i = 0; i < AV_CACHE_SLOTS; i++) {
        if (strcmp(s_av_slots[i].agent_id, agent_id) == 0) { target = i; break; }
        if (!s_av_slots[i].ready && empty < 0) empty = i;
    }
    if (target < 0) target = empty;
    if (target >= 0 && s_av_slots[target].px) {
        memcpy(s_av_slots[target].px, px, UI_AVATAR_PX * UI_AVATAR_PX * sizeof(uint16_t));
        snprintf(s_av_slots[target].agent_id, sizeof(s_av_slots[target].agent_id), "%s", agent_id);
        snprintf(s_av_slots[target].ico_key, sizeof(s_av_slots[target].ico_key), "%s", ico_key ? ico_key : "");
        s_av_slots[target].ready = true;
    }
    xSemaphoreGive(s_av_mux);
}

static void notify_avatar_for(const char *agent_id) {
    xSemaphoreTake(s_av_mux, portMAX_DELAY);
    snprintf(s_av_prio_id, sizeof(s_av_prio_id), "%s", agent_id ? agent_id : "");
    s_av_req_gen++;
    xSemaphoreGive(s_av_mux);
    if (s_avatar_th) xTaskNotifyGive(s_avatar_th);
}

/* Priority target first (instant from cache if present), then pre-cache all list avatars in PSRAM. */
static void avatar_task(void *arg) {
    (void)arg;
    uint16_t *scratch = (uint16_t *)heap_caps_malloc(UI_AVATAR_PX * UI_AVATAR_PX * sizeof(uint16_t), MALLOC_CAP_SPIRAM);
    for (int i = 0; i < AV_CACHE_SLOTS; i++) {
        s_av_slots[i].px = (uint16_t *)heap_caps_malloc(UI_AVATAR_PX * UI_AVATAR_PX * sizeof(uint16_t), MALLOC_CAP_SPIRAM);
    }
    if (!scratch) { ESP_LOGW(TAG, "avatar scratch alloc failed"); vTaskSuspend(NULL); return; }

    for (;;) {
        char prio[64];
        uint32_t gen;
        xSemaphoreTake(s_av_mux, portMAX_DELAY);
        gen = s_av_req_gen;
        snprintf(prio, sizeof(prio), "%s", s_av_prio_id[0] ? s_av_prio_id : g_rt_agent);
        xSemaphoreGive(s_av_mux);

        char auth_tok[1024], origin[1024];
        if (get_auth_token_copy(auth_tok, sizeof(auth_tok))) {
            derive_http_origin(g_server_url, origin, sizeof(origin));
            if (!apply_cached_avatar(prio, NULL)) {
                aic_agent_item_t it;
                bool have_item = get_list_item_copy(prio, &it);
                char name[96] = "";
                esp_err_t err;
                if (have_item && it.ico[0]) {
                    /* Direct ico URL from list: NO extra /agents/{id} JSON request */
                    err = agent_avatar_fetch_ico_rgb565(origin, auth_tok, it.ico, UI_AVATAR_PX, scratch);
                    if (name[0] == '\0') snprintf(name, sizeof(name), "%s", it.name);
                } else {
                    err = agent_avatar_fetch_rgb565(origin, auth_tok, prio, UI_AVATAR_PX, scratch, name, sizeof(name));
                }
                if (err == ESP_OK) {
                    store_cache_slot(prio, have_item ? it.ico : "", scratch);
                    if (strcmp(prio, g_rt_agent) == 0) {
                        ui_set_agent(name[0] ? name : prio, scratch);
                        ESP_LOGI(TAG, "priority avatar downloaded & applied: %s", name[0] ? name : prio);
                    }
                } else {
                    ESP_LOGW(TAG, "priority avatar fetch failed: %s", esp_err_to_name(err));
                }
            }
        }

        /* Background pre-cache remaining agents' avatars from list ico URLs; abort on new swipe */
        for (int i = 0; ; i++) {
            aic_agent_item_t it;
            bool skip = false, abort = false;
            xSemaphoreTake(s_av_mux, portMAX_DELAY);
            if (i >= s_agent_count || gen != s_av_req_gen) abort = true;
            else {
                it = s_agents[i];
                for (int s = 0; s < AV_CACHE_SLOTS; s++) {
                    if (slot_fresh_locked(&s_av_slots[s], it.id, it.ico)) { skip = true; break; }
                }
            }
            xSemaphoreGive(s_av_mux);
            if (abort) break;
            if (skip || !it.ico[0]) continue;

            char tok[1024], org[1024];
            if (get_auth_token_copy(tok, sizeof(tok))) {
                derive_http_origin(g_server_url, org, sizeof(org));
                if (agent_avatar_fetch_ico_rgb565(org, tok, it.ico, UI_AVATAR_PX, scratch) == ESP_OK) {
                    store_cache_slot(it.id, it.ico, scratch);
                    ESP_LOGI(TAG, "background pre-cached avatar: %s", it.name);
                    if (strcmp(it.id, g_rt_agent) == 0) ui_set_agent(it.name, scratch);
                }
            }
            ulTaskNotifyTake(pdTRUE, pdMS_TO_TICKS(200));
        }

        ulTaskNotifyTake(pdTRUE, pdMS_TO_TICKS(30000));
    }
}

/* ---- agent list & horizontal-swipe agent switch task (internal stack) ---- */

static void agent_ctrl_task(void *arg) {
    (void)arg;
    for (;;) {
        int step = 0;
        if (xQueueReceive(s_agent_q, &step, portMAX_DELAY) != pdTRUE) continue;

        char http_origin[1024];
        derive_http_origin(g_server_url, http_origin, sizeof(http_origin));
        char auth_tok[1024];
        if (!get_auth_token_copy(auth_tok, sizeof(auth_tok))) continue;

        if (s_agent_count == 0 || step == 0) {
            aic_agent_item_t *tmp = (aic_agent_item_t *)heap_caps_malloc(sizeof(aic_agent_item_t) * 16,
                                                                       MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT);
            int cnt = 0;
            if (tmp) {
                if (agent_list_fetch(http_origin, auth_tok, tmp, 16, &cnt) == ESP_OK && cnt > 0) {
                    xSemaphoreTake(s_av_mux, portMAX_DELAY);
                    memcpy(s_agents, tmp, sizeof(aic_agent_item_t) * cnt);
                    s_agent_count = cnt;
                    xSemaphoreGive(s_av_mux);
                }
                free(tmp);
            }
            if (cnt > 0) {
                s_agent_idx = 0;
                for (int i = 0; i < cnt; i++) {
                    if (strcmp(s_agents[i].id, g_rt_agent) == 0) { s_agent_idx = i; break; }
                }
                notify_avatar_for(g_rt_agent); /* kick avatar pre-cache for whole list */
            }
        }

        if (step == 0) continue; /* prewarm list only */

        if (s_agent_count <= 1) continue; /* single or unknown list: silent no-op on swipe */

        int next_idx = (s_agent_idx + step) % s_agent_count;
        if (next_idx < 0) next_idx += s_agent_count;
        s_agent_idx = next_idx;

        char new_id[64], new_name[64];
        snprintf(new_id, sizeof(new_id), "%s", s_agents[next_idx].id);
        snprintf(new_name, sizeof(new_name), "%s", s_agents[next_idx].name);

        snprintf(g_rt_agent, sizeof(g_rt_agent), "%s", new_id);
        s_nv_agent_dirty = true;
        s_nv_dirty_ms = esp_timer_get_time() / 1000LL;

        /* Switching agent never auto-starts a conversation: go back to standby first. */
        exit_conversation(NULL);
        ui_set_agent_name(new_name[0] ? new_name : new_id);
        ui_set_status("点下方按钮开始对话");

        if (g_rt) aic_realtime_set_agent(g_rt, new_id);
        apply_cached_avatar(new_id, new_name);
        notify_avatar_for(new_id);
    }
}

/* ---- Realtime callbacks ---- */

static void on_rt_state(aic_rt_state_t st, const char *detail, void *user) {
    (void)user; (void)detail;
    if (!g_conv_mode || st == AIC_RT_STATE_STOPPED) {
        ui_set_conversation_active(false);
        ui_set_phase(UI_PHASE_IDLE);
        ui_set_status("点下方按钮开始对话");
        return;
    }
    switch (st) {
        case AIC_RT_STATE_ONLINE:
            update_idle_voice_ui();
            break;
        case AIC_RT_STATE_CREATING_SESSION:
            ui_set_phase(UI_PHASE_BOOT);
            ui_set_status("正在准备语音…");
            break;
        case AIC_RT_STATE_CONNECTING:
            ui_set_phase(UI_PHASE_BOOT);
            ui_set_status("正在连接语音…");
            break;
        case AIC_RT_STATE_RECONNECTING:
            ui_set_phase(UI_PHASE_OFFLINE);
            ui_set_status("语音重连中…");
            break;
        default:
            ui_set_phase(UI_PHASE_OFFLINE);
            ui_set_status("语音未连接");
            break;
    }
}

static void on_rt_event(const aic_rt_cb_event_t *ev, void *user) {
    (void)user;
    switch (ev->type) {
        case AIC_RT_EV_READY:
            ESP_LOGI(TAG, "realtime ready in_rate=%d out_rate=%d", ev->sample_rate, ev->out_sample_rate);
            update_idle_voice_ui();
            break;
        case AIC_RT_EV_SPEECH_STARTED:
            s_last_active_ms = esp_timer_get_time() / 1000LL;
            s_last_user_input_ms = s_last_active_ms; /* real user voice input resets 5-min timer */
            if (ui_current_view() != UI_VIEW_MAIN) ui_show_view(UI_VIEW_MAIN);
            ui_set_phase(UI_PHASE_LISTENING);
            ui_set_status("正在听你说…");
            break;
        case AIC_RT_EV_USER_TRANSCRIPT_FINAL:
            ESP_LOGI(TAG, "user transcript final: %s", ev->text ? ev->text : "");
            s_last_user_input_ms = esp_timer_get_time() / 1000LL;
            ui_set_user_text(ev->text);
            ui_set_phase(UI_PHASE_THINKING);
            break;
        case AIC_RT_EV_ASSISTANT_STARTED:
            s_last_active_ms = esp_timer_get_time() / 1000LL;
            if (ui_current_view() != UI_VIEW_MAIN) ui_show_view(UI_VIEW_MAIN);
            ui_set_phase(UI_PHASE_SPEAKING);
            ui_set_status("正在回答…");
            break;
        case AIC_RT_EV_TRANSCRIPT_DELTA:
            ui_set_phase(UI_PHASE_SPEAKING);
            ui_append_assist(ev->text);
            break;
        case AIC_RT_EV_ASSISTANT_DONE:
            update_idle_voice_ui();
            break;
        case AIC_RT_EV_TURN_INTERRUPTED:
            ui_clear_assist();
            update_idle_voice_ui();
            break;
        case AIC_RT_EV_ERROR:
            ESP_LOGW(TAG, "rt event error: %s", ev->text);
            ui_set_phase(UI_PHASE_OFFLINE);
            ui_set_status("语音异常，重试中…");
            break;
        default:
            break;
    }
}

/* ---- AIC exec tools (`sysinfo`, `board`, `voice`) ---- */

static int tool_sysinfo(aic_cmd_ctx_t *ctx) {
    uint32_t up_ms = (uint32_t)(esp_timer_get_time() / 1000ULL);
    uint32_t free_heap = esp_get_free_heap_size();
    uint32_t free_psram = (uint32_t)heap_caps_get_free_size(MALLOC_CAP_SPIRAM);
    uint32_t total_psram = (uint32_t)heap_caps_get_total_size(MALLOC_CAP_SPIRAM);
    uint32_t flash_bytes = 0;
    esp_flash_get_physical_size(NULL, &flash_bytes);
    esp_chip_info_t ci;
    esp_chip_info(&ci);
    const esp_app_desc_t *desc = esp_app_get_description();

    wifi_ap_record_t ap;
    int has_ap = (esp_wifi_sta_get_ap_info(&ap) == ESP_OK);

    aic_cmd_printf(ctx, "host_id=%s\n", g_client ? aic_client_host_id(g_client) : "");
    aic_cmd_printf(ctx, "chip=esp32s3 rev=%d.%d cores=%d\n", (int)ci.revision / 100, (int)ci.revision % 100, (int)ci.cores);
    aic_cmd_printf(ctx, "fw_version=%s idf_version=%s\n", desc->version, desc->idf_ver);
    aic_cmd_printf(ctx, "uptime_ms=%u free_heap=%u psram_free=%u psram_total=%u flash_bytes=%u\n",
                   (unsigned)up_ms, (unsigned)free_heap, (unsigned)free_psram, (unsigned)total_psram, (unsigned)flash_bytes);
    aic_cmd_printf(ctx, "dma_free=%u dma_largest=%u\n",
                   (unsigned)heap_caps_get_free_size(MALLOC_CAP_DMA),
                   (unsigned)heap_caps_get_largest_free_block(MALLOC_CAP_DMA));
    aic_cmd_printf(ctx, "ip=%s wifi_ssid=%s rssi=%d\n", g_ip_str, g_wifi_ssid, has_ap ? (int)ap.rssi : 0);
    aic_cmd_printf(ctx, "rt_model=%s rt_agent=%s rt_state=%d\n", g_rt_model, g_rt_agent, (int)aic_realtime_state(g_rt));
    return 0;
}

static int tool_board(aic_cmd_ctx_t *ctx) {
    const char *sub = aic_cmd_pos(ctx, 0);
    if (!sub) sub = "info";
    if (strcmp(sub, "battery") == 0 || strcmp(sub, "info") == 0) {
        bsp_battery_data_t bat = {0};
        bsp_battery_get_data(&bat);
        aic_cmd_printf(ctx, "pmic=%s voltage_v=%.2f battery_percent=%d charging=%d\n",
                       bsp_battery_get_pmic_type() == BSP_PMIC_V2_AXP2101 ? "AXP2101(V2)" : "ADC(V1)",
                       (double)bat.voltage_v, bat.percent, bat.charging ? 1 : 0);
        if (strcmp(sub, "battery") == 0) return 0;
        aic_cmd_printf(ctx, "ip=%s rssi_ssid=%s volume=%d mic_muted=%d volume_rt=%d\n",
                       g_ip_str, g_wifi_ssid, audio_io_get_volume(),
                       aic_realtime_is_mic_muted(g_rt) ? 1 : 0, 0);
        return 0;
    }
    if (strcmp(sub, "volume") == 0) {
        const char *v = aic_cmd_flag(ctx, "--value");
        int vol = v ? atoi(v) : -1;
        if (vol < 0) { aic_cmd_puts(ctx, "usage: board volume --value <0-100>\n"); return 2; }
        audio_io_set_volume(vol);
        nvs_set_u8(g_nvs, "vol", (uint8_t)vol);
        nvs_commit(g_nvs);
        ui_show_meter("音量", vol, 0x22D3EE);
        aic_cmd_printf(ctx, "volume set to %d\n", vol);
        return 0;
    }
    if (strcmp(sub, "screen") == 0) {
        const char *sub2 = aic_cmd_pos(ctx, 1);
        if (sub2 && strcmp(sub2, "brightness") == 0) {
            const char *v = aic_cmd_flag(ctx, "--value");
            int pct = v ? atoi(v) : -1;
            if (pct < 0 || pct > 100) { aic_cmd_puts(ctx, "usage: board screen brightness --value <0-100>\n"); return 2; }
            g_user_bright = pct;
            s_applied_bright = pct;
            bsp_display_backlight_set((uint8_t)pct);
            nvs_set_u8(g_nvs, "bright", (uint8_t)pct);
            nvs_commit(g_nvs);
            ui_show_meter("亮度", pct, 0xF59E0B);
            aic_cmd_printf(ctx, "brightness set to %d\n", pct);
            return 0;
        }
        if (sub2 && strcmp(sub2, "message") == 0) {
            const char *txt = aic_cmd_flag(ctx, "--text");
            if (!txt) txt = aic_cmd_flag(ctx, "--msg");
            if (!txt) txt = aic_cmd_flag(ctx, "--text=");
            if (!txt) txt = aic_cmd_pos(ctx, 2);
            if (!txt || !txt[0]) { aic_cmd_puts(ctx, "usage: board screen message --text <text>\n"); return 2; }
            ui_set_status("AI 消息");
            ui_set_assist_full(txt);
            aic_cmd_puts(ctx, "message displayed on screen\n");
            return 0;
        }
        aic_cmd_puts(ctx, "usage: board screen brightness|message ...\n");
        return 2;
    }
    aic_cmd_puts(ctx, "board subcommands: info, battery, volume --value N, screen brightness --value N, screen message --text T\n");
    return 2;
}

static int tool_voice(aic_cmd_ctx_t *ctx) {
    const char *sub = aic_cmd_pos(ctx, 0);
    if (!sub || strcmp(sub, "status") == 0) {
        aic_cmd_printf(ctx, "rt_state=%d model=%s session_id=%s\n",
                       (int)aic_realtime_state(g_rt), g_rt_model, g_rt ? aic_realtime_session_id(g_rt) : "");
        aic_cmd_printf(ctx, "in_rate=%d out_rate=%d mic_muted=%d\n",
                       g_rt ? aic_realtime_input_sample_rate(g_rt) : 0,
                       g_rt ? aic_realtime_output_sample_rate(g_rt) : 0,
                       aic_realtime_is_mic_muted(g_rt) ? 1 : 0);
        aic_cmd_printf(ctx, "mic_samples_sent=%llu speaker_samples_played=%llu speaker_active=%d\n",
                       (unsigned long long)audio_io_mic_samples_sent(),
                       (unsigned long long)audio_io_speaker_samples_played(),
                       audio_io_speaker_active() ? 1 : 0);
        return 0;
    }
    if (strcmp(sub, "mute") == 0) {
        const char *v = aic_cmd_flag(ctx, "--on");
        if (!v) v = aic_cmd_pos(ctx, 1);
        int on = (v && strcmp(v, "1") == 0) || (v && strcmp(v, "true") == 0) ? 1 : 0;
        aic_realtime_set_mic_muted(g_rt, on != 0);
        ui_set_phase(on ? UI_PHASE_MUTED : UI_PHASE_IDLE);
        ui_set_status(on ? "已静音" : "请说话");
        aic_cmd_printf(ctx, "mic_muted=%d\n", on);
        return 0;
    }
    if (strcmp(sub, "interrupt") == 0) {
        aic_realtime_interrupt(g_rt);
        ui_set_status("已打断");
        aic_cmd_puts(ctx, "interrupt sent\n");
        return 0;
    }
    if (strcmp(sub, "ask") == 0) {
        const char *txt = aic_cmd_flag(ctx, "--text");
        if (!txt) txt = aic_cmd_flag(ctx, "--msg");
        if (!txt) txt = aic_cmd_pos(ctx, 1);
        if (!txt || !txt[0]) { aic_cmd_puts(ctx, "usage: voice ask --text \"...\"\n"); return 2; }
        ui_clear_assist();
        ui_set_user_text(txt);
        ui_set_phase(UI_PHASE_THINKING);
        ui_set_status("思考中…");
        esp_err_t err = aic_realtime_send_text(g_rt, txt);
        aic_cmd_printf(ctx, "ask sent (%s): %s\n", esp_err_to_name(err), txt);
        return err == ESP_OK ? 0 : 1;
    }
    aic_cmd_puts(ctx, "voice subcommands: status, mute --on 0|1, interrupt, ask --text T\n");
    return 2;
}

/* ---- Start device stacks once IP + config are present ---- */

static void start_stacks_if_ready(void) {
    bool ip_ok = (xEventGroupGetBits(g_evt) & EVT_GOT_IP) != 0;
    if (!ip_ok || !device_is_configured()) {
        ESP_LOGI(TAG, "stacks idle (ip=%d server=%d cred=%d)", (int)ip_ok, g_server_url[0] != 0, g_credential[0] != 0);
        if (!device_is_configured()) {
            show_setup_guide();
        } else {
            ui_set_phase(UI_PHASE_IDLE);
            ui_set_status("正在连接网络…");
        }
        return;
    }
    if (!g_client) {
        aic_client_config_t ccfg = {
            .server_url = g_server_url,
            .credential = g_credential,
            .device_type = "esp32",
        };
        esp_err_t client_err = aic_client_init(&ccfg, &g_client);
        if (client_err == ESP_OK) {
            aic_client_register_cmd(g_client, &(aic_cmd_entry_t){
                .name = "sysinfo", .help = "Show device system & network status", .run = tool_sysinfo});
            aic_client_register_cmd(g_client, &(aic_cmd_entry_t){
                .name = "board", .help = "Board controls: info|battery|volume|screen brightness|screen message", .run = tool_board});
            aic_client_register_cmd(g_client, &(aic_cmd_entry_t){
                .name = "voice", .help = "Voice controls: status|mute|interrupt|ask --text ...", .run = tool_voice});
            esp_err_t start_err = aic_client_start(g_client);
            if (start_err != ESP_OK) {
                ESP_LOGE(TAG, "NATS client start failed: %s", esp_err_to_name(start_err));
                if (aic_client_destroy(g_client) == ESP_OK) g_client = NULL;
            }
        } else {
            ESP_LOGE(TAG, "NATS client init failed: %s", esp_err_to_name(client_err));
        }
    }

    if (!g_rt) {
        aic_realtime_config_t rcfg = {
            .server_url = g_server_url,
            .credential = g_credential,
            .model = g_rt_model,
            .agent_id = g_rt_agent[0] ? g_rt_agent : NULL,
            .voice = g_voice_id[0] ? g_voice_id : NULL,
            .session_id = NULL,
            .echo_guard_ms = 500, /* half-duplex echo guard during speaker playback + I2S drain tail */
            .on_state = on_rt_state,
            .on_event = on_rt_event,
        };
        esp_err_t realtime_err = aic_realtime_init(&rcfg, &g_rt);
        if (realtime_err == ESP_OK) {
            aic_realtime_set_conversation_enabled(g_rt, g_conv_mode); /* default OFF: no auto session */
            aic_realtime_start(g_rt);
            audio_io_start(g_rt);
            if (!g_conv_mode) {
                ui_set_phase(UI_PHASE_IDLE);
                ui_set_status("点下方按钮开始对话");
            }
        } else {
            ESP_LOGE(TAG, "realtime init failed: %s", esp_err_to_name(realtime_err));
        }
    }

}

static void maybe_start_avatar_impl(bool ip_ok) {
    if (!ip_ok || s_avatar_th) return;
    if (xTaskCreatePinnedToCoreWithCaps(avatar_task, "avatar_fetch", 16384, NULL, 4, &s_avatar_th, 1,
                                       MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) != pdPASS) {
        s_avatar_th = NULL;
        ESP_LOGW(TAG, "avatar task create failed, retry later");
    }
}

static void update_clock_view_text(void) {
    static int s_last_sec_shown = -1;
    int64_t epoch_ms = g_client ? aic_client_epoch_ms(g_client) : 0;
    if (epoch_ms <= 0) return;
    /* Epoch ms is UTC; format in UTC+8 local time without TZ database. */
    time_t local_s = (time_t)((epoch_ms + 8LL * 3600LL * 1000LL) / 1000LL);
    struct tm tmv;
    gmtime_r(&local_s, &tmv);
    if (tmv.tm_sec == s_last_sec_shown) return;
    s_last_sec_shown = tmv.tm_sec;

    char hhmm[16], date[40];
    static const char *const wdays[] = {"日", "一", "二", "三", "四", "五", "六"};
    snprintf(hhmm, sizeof(hhmm), "%02d:%02d", tmv.tm_hour, tmv.tm_min);
    int wd = (tmv.tm_wday >= 0 && tmv.tm_wday <= 6) ? tmv.tm_wday : 0;
    snprintf(date, sizeof(date), "%d月%d日 星期%s", tmv.tm_mon + 1, tmv.tm_mday, wdays[wd]);
    ui_set_clock_text(hhmm, date, tmv.tm_sec);
}

/* Internal-RAM stack: sole writer of user preference NVS + power/housekeeping + clock. */
static void housekeeping_task(void *arg) {
    (void)arg;
    int bat_tick = 0;
    for (;;) {
        EventBits_t bits = xEventGroupWaitBits(g_evt, EVT_NET_READY_START, pdTRUE, pdFALSE, pdMS_TO_TICKS(500));
        if (bits & EVT_NET_READY_START) start_stacks_if_ready();

        int64_t now = esp_timer_get_time() / 1000LL;
        if (s_nearby_reboot_at_ms && now >= s_nearby_reboot_at_ms) {
            s_nearby_reboot_at_ms = 0;
            schedule_reboot();
        }
        maybe_start_avatar_impl((xEventGroupGetBits(g_evt) & EVT_GOT_IP) != 0);

        /* Auto-exit conversation after 5 minutes without real user speech input */
        if (g_conv_mode && now - s_last_user_input_ms >= CONV_IDLE_TIMEOUT_MS) {
            ESP_LOGI(TAG, "5min without user speech input: auto exit conversation");
            exit_conversation("5分钟未说话，已退出");
        }

        /* Debounced NVS writes for touch preferences */
        if ((s_nv_vol_dirty || s_nv_bright_dirty || s_nv_agent_dirty) && now - s_nv_dirty_ms >= 1000) {
            if (s_nv_vol_dirty) { nvs_set_u8(g_nvs, "vol", (uint8_t)audio_io_get_volume()); s_nv_vol_dirty = false; }
            if (s_nv_bright_dirty) { nvs_set_u8(g_nvs, "bright", (uint8_t)g_user_bright); s_nv_bright_dirty = false; }
            if (s_nv_agent_dirty) { nvs_set_str(g_nvs, "rt_agent", g_rt_agent); s_nv_agent_dirty = false; }
            nvs_commit(g_nvs);
        }

        /* Safe power-off requested by long-press progress ring. Never leave UI hung on shutdown text. */
        if (s_shutdown_req) {
            bsp_battery_data_t sbat = {0};
            bsp_battery_get_data(&sbat);
            s_shutdown_req = false;
            if (sbat.charging) {
                /* USB external power keeps board rails alive on this power IC path */
                ESP_LOGW(TAG, "shutdown requested on external USB power: ask user to unplug first");
                mark_user_active();
                ui_set_status("请拔掉 USB 后关机");
                ui_show_toast("请先拔掉 USB", 0xF59E0B);
            } else {
                ui_set_status("正在关机…");
                vTaskDelay(pdMS_TO_TICKS(500));
                bsp_power_shutdown(); /* returns only if power was NOT cut */
                ESP_LOGE(TAG, "soft power-off returned without power-off; recovering UI");
                mark_user_active();
                ui_set_status("关机未生效，请重试");
                ui_show_toast("关机未生效", 0xF59E0B);
            }
        }

        /* Battery / charging micro icon every ~2s */
        if (++bat_tick >= 4) {
            bat_tick = 0;
            bsp_battery_data_t bat = {0};
            bsp_battery_get_data(&bat);
            ui_set_power_meta(bat.percent, bat.charging != 0);
        }

        update_clock_view_text();

        /* Idle backlight dim & auto clock dial view after 3 min idle */
        bool active = (now - s_last_active_ms < 30000) || audio_io_speaker_active();
        int target_b = active ? g_user_bright : 20;
        if (target_b != s_applied_bright) {
            s_applied_bright = target_b;
            bsp_display_backlight_set((uint8_t)target_b);
        }
        if (g_client && aic_client_state(g_client) == AIC_CLIENT_ONLINE &&
            !active && (now - s_last_active_ms > 180000) &&
            ui_current_view() == UI_VIEW_MAIN) {
            ui_show_view(UI_VIEW_CLOCK);
        }

        /* Pre-fetch agents list silently once online so first swipe is fast */
        if (!s_list_prewarm_requested && g_client && aic_client_state(g_client) == AIC_CLIENT_ONLINE && s_agent_q) {
            int z = 0;
            if (xQueueSend(s_agent_q, &z, 0) == pdTRUE) s_list_prewarm_requested = true;
        }
    }
}

void app_main(void) {
    esp_err_t ret = nvs_flash_init();
    if (ret == ESP_ERR_NVS_NO_FREE_PAGES || ret == ESP_ERR_NVS_NEW_VERSION_FOUND) {
        ESP_ERROR_CHECK(nvs_flash_erase());
        ret = nvs_flash_init();
    }
    ESP_ERROR_CHECK(ret);
    ESP_ERROR_CHECK(nvs_open(NVS_NS, NVS_READWRITE, &g_nvs));
    g_evt = xEventGroupCreate();

    size_t len = sizeof(g_wifi_ssid) - 1;
    nvs_get_str(g_nvs, "wifi_ssid", g_wifi_ssid, &len);
    len = sizeof(g_server_url) - 1;
    nvs_get_str(g_nvs, "server_url", g_server_url, &len);
    len = sizeof(g_credential) - 1;
    nvs_get_str(g_nvs, "cred", g_credential, &len);
    len = sizeof(g_rt_model) - 1;
    nvs_get_str(g_nvs, "rt_model", g_rt_model, &len);
    len = sizeof(g_rt_agent) - 1;
    nvs_get_str(g_nvs, "rt_agent", g_rt_agent, &len);
    len = sizeof(g_voice_id) - 1;
    nvs_get_str(g_nvs, "voice_id", g_voice_id, &len);

    uint8_t bright_u8 = 80;
    if (nvs_get_u8(g_nvs, "bright", &bright_u8) == ESP_OK && bright_u8 >= 10 && bright_u8 <= 100) {
        g_user_bright = bright_u8;
    }
    s_applied_bright = g_user_bright;
    s_last_active_ms = esp_timer_get_time() / 1000LL;
    s_agent_q = xQueueCreate(8, sizeof(int));
    s_av_mux = xSemaphoreCreateMutex();

    /* Board hardware & UI */
    if (bsp_display_init() == ESP_OK) {
        bsp_display_backlight_set((uint8_t)g_user_bright);
        bsp_battery_init();
        bsp_power_init();
        if (ui_init()) ui_set_action_cb(ui_action_handler, NULL);
    } else {
        ESP_LOGE(TAG, "bsp_display_init failed (headless mode)");
    }
    if (audio_io_init() != ESP_OK) {
        ESP_LOGW(TAG, "audio_io_init failed");
    }

    uint8_t vol_u8 = 75;
    if (nvs_get_u8(g_nvs, "vol", &vol_u8) == ESP_OK) audio_io_set_volume(vol_u8);

    start_console_repl();
    aic_nearby_config_t nearby_config = {
        .device_name = "AIC ESP32",
        .client_type = "esp32",
        .client_os = "esp32",
        .on_apply = nearby_apply,
    };
    esp_err_t nearby_err = aic_nearby_config_start(&nearby_config);
    if (nearby_err != ESP_OK) ESP_LOGE(TAG, "nearby BLE configuration failed: %s", esp_err_to_name(nearby_err));
    wifi_init_sta();
    /* Empty NVS never produces an IP event: publish the setup guide explicitly
     * instead of leaving ui.c's initial "正在启动…" on screen forever. */
    start_stacks_if_ready();
    printf("\nAIC ESP firmware ready (voice=native). Serial: show_cfg, set_server, set_key, set_wifi, set_rt_model, set_rt_agent, reboot\n");

    /* agent_ctrl does no flash/NVS writes (housekeeping persists NVS): PSRAM stack saves 8KB internal */
    xTaskCreateWithCaps(agent_ctrl_task, "agent_ctrl", 10240, NULL, 4, NULL, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT);
    /* Internal RAM stack: performs NVS flash writes */
    xTaskCreate(housekeeping_task, "housekeeping", 6144, NULL, 4, NULL);
    for (;;) vTaskSuspend(NULL);
}
