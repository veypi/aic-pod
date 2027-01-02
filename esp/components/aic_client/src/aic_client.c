#include "aic_client.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "freertos/queue.h"
#include "freertos/event_groups.h"
#include "freertos/semphr.h"
#include "freertos/idf_additions.h"

#include "esp_log.h"
#include "esp_timer.h"
#include "esp_heap_caps.h"
#include "esp_system.h"
#include "esp_crt_bundle.h"
#include "esp_http_client.h"
#include "esp_websocket_client.h"

#include "aic_creds.h"
#include "aic_json.h"
#include "aic_nats_wire.h"
#include "aic_protocol.h"

static const char *TAG = "aic_client";

#define EV_WS_CONNECTED  (1u << 0)
#define EV_WS_DISCONNECT (1u << 1)
#define EV_NATS_PONG     (1u << 2)
#define EV_NATS_ERR      (1u << 3)
#define EV_STOP          (1u << 4)
#define EV_WORKERS_DONE  (1u << 5)

#define JW_LIT(w, lit) aic_jw_raw((w), (lit), sizeof(lit) - 1)

#define MAX_RUN_SLOTS 8
#define RX_STREAM_CAP (CONFIG_AIC_CLIENT_MAX_REQUEST_BYTES + 8192)
#define TX_FRAME_CAP  (CONFIG_AIC_CLIENT_MAX_REPLY_BYTES + 4096)
#define WORKER_ARENA_CAP (CONFIG_AIC_CLIENT_MAX_REQUEST_BYTES * 6 + 32768)
#define PREIMAGE_CAP  (CONFIG_AIC_CLIENT_MAX_REQUEST_BYTES * 2 + 4096)
#define RESP_JSON_CAP (CONFIG_AIC_CLIENT_MAX_REPLY_BYTES + 4096)

typedef struct {
    char *payload;
    size_t len;
    char subject[192];
    char reply[256];
} job_msg_t;

typedef struct {
    int used;
    volatile int cancel_flag;
    char req_id[129];
    char origin[129];
} run_slot_t;

struct aic_client {
    char *server_url;
    char *http_base;
    char *wss_url;
    char *time_url;
    char *protocol_url;
    char *credential;
    char cred_buf[4096];
    aic_creds_t cred;
    char ktool[44];

    char device_name[64];
    char device_type[24];

    char client_version[64];
    const char *cert_pem;

    void (*on_state)(aic_client_state_t, const char *, void *);
    void *on_state_user;

    volatile aic_client_state_t state;
    portMUX_TYPE clock_mux;
    int64_t clock_offset_ms;
    int64_t clock_offset_set; /* 0 = never synced */
    int64_t last_clock_sync_mono_ms;

    aic_dispatcher_t disp;
    SemaphoreHandle_t disp_mutex;

    SemaphoreHandle_t tx_mutex;
    SemaphoreHandle_t run_mutex;
    SemaphoreHandle_t nonce_mutex;
    aic_nonce_cache_t nonces;

    EventGroupHandle_t events;
    QueueHandle_t job_q;
    esp_websocket_client_handle_t ws;
    bool ws_open;

    uint8_t *rx_stream_buf;
    aic_nats_stream_t nats;
    char *tx_buf;
    char last_err[128];

    run_slot_t runs[MAX_RUN_SLOTS];

    TaskHandle_t sup_task;
    TaskHandle_t workers[CONFIG_AIC_CLIENT_WORKERS];
    bool started;
    volatile bool sup_exited;
    volatile int workers_alive;
};

static int64_t mono_ms(void) { return esp_timer_get_time() / 1000LL; }

int64_t aic_client_epoch_ms(aic_client_handle_t h);

static int64_t clock_now_ms(aic_client_handle_t h) {
    taskENTER_CRITICAL(&h->clock_mux);
    int64_t off = h->clock_offset_ms;
    taskEXIT_CRITICAL(&h->clock_mux);
    return mono_ms() + off;
}

static void set_state(aic_client_handle_t h, aic_client_state_t st, const char *detail) {
    h->state = st;
    ESP_LOGI(TAG, "state -> %d (%s)", (int)st, detail ? detail : "");
    if (h->on_state) h->on_state(st, detail, h->on_state_user);
}

static void *xmem(size_t n) {
    void *p = heap_caps_malloc(n, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT);
    if (!p) p = heap_caps_malloc(n, MALLOC_CAP_8BIT);
    return p;
}

int aic_client_derive_nats_url(const char *server_url, char *out, size_t out_cap) {
    if (!server_url || !out || out_cap < 16) return 0;
    while (*server_url == ' ' || *server_url == '\t') server_url++;
    char tmp[1024];
    size_t n = strlen(server_url);
    while (n > 0 && (server_url[n - 1] == '/' || server_url[n - 1] == ' ' || server_url[n - 1] == '\t')) n--;
    if (n >= sizeof(tmp)) return 0;
    memcpy(tmp, server_url, n);
    tmp[n] = '\0';

    char *rest = tmp;
    const char *ws_scheme = NULL;
    if (strncmp(rest, "https://", 8) == 0) { rest += 8; ws_scheme = "wss://"; }
    else if (strncmp(rest, "http://", 7) == 0) { rest += 7; ws_scheme = "ws://"; }
    else if (strncmp(rest, "wss://", 6) == 0) { rest += 6; ws_scheme = "wss://"; }
    else if (strncmp(rest, "ws://", 5) == 0) { rest += 5; ws_scheme = "ws://"; }
    else { ws_scheme = "wss://"; }
    if (!rest[0]) return 0;
    int len = snprintf(out, out_cap, "%s%s/api/link", ws_scheme, rest);
    return len > 0 && (size_t)len < out_cap;
}

static char *derive_http_url(const char *server_url, const char *suffix) {
    char tmp[1024];
    size_t n = strlen(server_url);
    while (n > 0 && server_url[n - 1] == '/') n--;
    if (n >= sizeof(tmp)) return NULL;
    memcpy(tmp, server_url, n);
    tmp[n] = '\0';
    const char *http_scheme = "http://";
    char *rest = tmp;
    if (strncmp(rest, "https://", 8) == 0) { http_scheme = "https://"; rest += 8; }
    else if (strncmp(rest, "http://", 7) == 0) { http_scheme = "http://"; rest += 7; }
    else if (strncmp(rest, "wss://", 6) == 0) { http_scheme = "https://"; rest += 6; }
    else if (strncmp(rest, "ws://", 5) == 0) { http_scheme = "http://"; rest += 5; }
    if (!rest[0]) return NULL;
    size_t total = strlen(http_scheme) + strlen(rest) + strlen(suffix) + 1;
    char *out = malloc(total);
    if (!out) return NULL;
    snprintf(out, total, "%s%s%s", http_scheme, rest, suffix);
    return out;
}

/* ---- NATS sending ---- */

static int nats_send_bytes(aic_client_handle_t h, const uint8_t *data, size_t len) {
    SemaphoreHandle_t m = h->tx_mutex;
    if (xSemaphoreTake(m, pdMS_TO_TICKS(6000)) != pdTRUE) return 0;
    int sent = -1;
    if (h->ws && h->ws_open && (xEventGroupGetBits(h->events) & EV_WS_CONNECTED)) {
        sent = esp_websocket_client_send_text(h->ws, (const char *)data, (int)len, pdMS_TO_TICKS(5000));
    }
    xSemaphoreGive(m);
    if (sent < 0 || (size_t)sent != len) {
        ESP_LOGW(TAG, "ws send failed (len=%u sent=%d)", (unsigned)len, sent);
        return 0;
    }
    return 1;
}

static void nats_send_simple(aic_client_handle_t h, const char *verb) {
    char buf[32];
    int n = aic_nats_build_simple(buf, sizeof(buf), verb);
    if (n > 0) nats_send_bytes(h, (const uint8_t *)buf, (size_t)n);
}

static void nats_publish(aic_client_handle_t h, const char *subject, const char *reply,
                         const uint8_t *body, size_t body_len) {
    /* Build under tx_mutex into shared tx_buf so concurrent workers cannot race */
    SemaphoreHandle_t m = h->tx_mutex;
    if (xSemaphoreTake(m, pdMS_TO_TICKS(6000)) != pdTRUE) return;
    if (h->ws && h->ws_open && (xEventGroupGetBits(h->events) & EV_WS_CONNECTED)) {
        int n = aic_nats_build_pub(h->tx_buf, TX_FRAME_CAP, subject, reply, body, body_len);
        if (n > 0) {
            int sent = esp_websocket_client_send_text(h->ws, h->tx_buf, n, pdMS_TO_TICKS(5000));
            if (sent != n) ESP_LOGW(TAG, "PUB send short/failed (%d != %d)", sent, n);
        } else {
            ESP_LOGW(TAG, "PUB frame exceeds TX buffer");
        }
    }
    xSemaphoreGive(m);
}

/* ---- caps & presence ---- */

static int build_caps(aic_client_handle_t h, char *buf, size_t cap) {
    aic_jw_t w;
    aic_jw_init(&w, buf, cap);
    aic_jw_ch(&w, '{');
    int f = 1;
    aic_jw_field_prefix(&w, &f, "tool_protocols");
    JW_LIT(&w, "[\"" AIC_PROTOCOL_NAME "\"]");
    aic_jw_kv_str(&w, &f, "host_id", h->cred.host_id, 36);
    aic_jw_field_prefix(&w, &f, "credential_ver");
    aic_jw_int64(&w, (int64_t)h->cred.ver);
    aic_jw_kv_str(&w, &f, "client_version", h->client_version, strlen(h->client_version));
    aic_jw_kv_str(&w, &f, "device_type", h->device_type, strlen(h->device_type));
    aic_jw_kv_str(&w, &f, "exec_lang", "cmd", 3); /* 单命令行分发（非 vsh shell）：commands 发现，禁管道 */
    aic_jw_kv_str(&w, &f, "hostname", h->device_name, strlen(h->device_name));
    aic_jw_field_prefix(&w, &f, "device_info");
    JW_LIT(&w, "{\"os\":\"freertos\",\"arch\":\"xtensa\",\"num_cpu\":2}");
    aic_jw_field_prefix(&w, &f, "fs");
    JW_LIT(&w, "{\"actions\":[]}");
    aic_jw_ch(&w, '}');
    return w.failed ? -1 : (int)w.len;
}

static int build_presence(aic_client_handle_t h, char *buf, size_t cap) {
    char rfc[40];
    int64_t pms = clock_now_ms(h);
    time_t sec = (time_t)(pms / 1000);
    struct tm tmv;
    gmtime_r(&sec, &tmv);
    snprintf(rfc, sizeof(rfc), "%04d-%02d-%02dT%02d:%02d:%02dZ",
             tmv.tm_year + 1900, tmv.tm_mon + 1, tmv.tm_mday, tmv.tm_hour, tmv.tm_min, tmv.tm_sec);

    aic_jw_t w;
    aic_jw_init(&w, buf, cap);
    aic_jw_ch(&w, '{');
    int f = 1;
    aic_jw_kv_str(&w, &f, "host_id", h->cred.host_id, 36);
    aic_jw_field_prefix(&w, &f, "credential_ver");
    aic_jw_int64(&w, (int64_t)h->cred.ver);
    aic_jw_field_prefix(&w, &f, "running");
    aic_jw_raw(&w, "1", 1);
    aic_jw_kv_str(&w, &f, "sent_at", rfc, strlen(rfc));
    aic_jw_ch(&w, '}');
    return w.failed ? -1 : (int)w.len;
}

static void publish_caps_presence(aic_client_handle_t h) {
    char subj[256];
    snprintf(subj, sizeof(subj), "u.%s.hup.%s.caps", h->cred.uid, h->cred.host_id);
    /* Use local heap small payload buffer to avoid clobbering shared tx_buf during build */
    char *body = (char *)malloc(2048);
    if (!body) return;
    if (build_caps(h, body, 2048) > 0) nats_publish(h, subj, NULL, (const uint8_t *)body, strlen(body));

    snprintf(subj, sizeof(subj), "u.%s.hup.%s.presence", h->cred.uid, h->cred.host_id);
    if (build_presence(h, body, 2048) > 0) nats_publish(h, subj, NULL, (const uint8_t *)body, strlen(body));
    free(body);
}

static void publish_heartbeat_only(aic_client_handle_t h) {
    char subj[256];
    char body[256];
    snprintf(subj, sizeof(subj), "u.%s.hup.%s.presence", h->cred.uid, h->cred.host_id);
    if (build_presence(h, body, sizeof(body)) > 0) nats_publish(h, subj, NULL, (const uint8_t *)body, strlen(body));
}

/* ---- clock sync via GET /api/time ---- */

static void clock_sync_once(aic_client_handle_t h) {
    int64_t t0 = mono_ms();
    esp_http_client_config_t cfg = {
        .url = h->time_url,
        .method = HTTP_METHOD_GET,
        .timeout_ms = 5000,
        .buffer_size = 2048,
        .buffer_size_tx = 1024,
    };
    if (h->cert_pem) cfg.cert_pem = h->cert_pem;
    else cfg.crt_bundle_attach = esp_crt_bundle_attach;

    esp_http_client_handle_t client = esp_http_client_init(&cfg);
    if (!client) return;
    char body[512];
    int total = 0;
    int status = 0;
    if (esp_http_client_open(client, 0) == ESP_OK) {
        esp_http_client_fetch_headers(client);
        status = esp_http_client_get_status_code(client);
        if (status == 200) {
            for (;;) {
                int r = esp_http_client_read(client, body + total, (int)sizeof(body) - 1 - total);
                if (r <= 0) break;
                total += r;
                if (total >= (int)sizeof(body) - 1) break;
            }
            body[total] = '\0';
        }
    }
    int64_t t1 = mono_ms();
    esp_http_client_cleanup(client);
    if (status != 200 || total <= 0) {
        ESP_LOGW(TAG, "clock sync failed status=%d", status);
        return;
    }
    uint8_t *ar_buf = malloc(4096);
    if (!ar_buf) return;
    aic_arena_t ar;
    aic_arena_init(&ar, ar_buf, 4096);
    aic_json_node_t *root = NULL;
    char err[64];
    int64_t server_ms = 0;
    if (aic_json_parse(body, (size_t)total, &ar, &root, err, sizeof(err)) &&
        aic_json_get_int64(aic_json_obj_get(root, "now"), &server_ms) && server_ms > 0) {
        int64_t mid = t0 + (t1 - t0) / 2;
        int64_t off = server_ms - mid;
        taskENTER_CRITICAL(&h->clock_mux);
        h->clock_offset_ms = off;
        h->clock_offset_set = 1;
        taskEXIT_CRITICAL(&h->clock_mux);
        h->last_clock_sync_mono_ms = t1;
        ESP_LOGI(TAG, "clock synced offset=%lld ms", (long long)off);
    }
    free(ar_buf);
}

/* ---- protocol min version query via GET /api/link/protocol ---- */

static int check_protocol_upgrade_required(aic_client_handle_t h) {
    if (!h->protocol_url) return 0;
    esp_http_client_config_t cfg = {
        .url = h->protocol_url,
        .method = HTTP_METHOD_GET,
        .timeout_ms = 4000,
        .buffer_size = 2048,
        .buffer_size_tx = 1024,
    };
    if (h->cert_pem) cfg.cert_pem = h->cert_pem;
    else cfg.crt_bundle_attach = esp_crt_bundle_attach;

    esp_http_client_handle_t client = esp_http_client_init(&cfg);
    if (!client) return 0;
    char body[512];
    int total = 0, status = 0;
    if (esp_http_client_open(client, 0) == ESP_OK) {
        esp_http_client_fetch_headers(client);
        status = esp_http_client_get_status_code(client);
        if (status == 200) {
            for (;;) {
                int r = esp_http_client_read(client, body + total, (int)sizeof(body) - 1 - total);
                if (r <= 0) break;
                total += r;
                if (total >= (int)sizeof(body) - 1) break;
            }
            body[total] = '\0';
        }
    }
    esp_http_client_cleanup(client);
    if (status != 200 || total <= 0) return 0;

    uint8_t *ar_buf = malloc(4096);
    if (!ar_buf) return 0;
    aic_arena_t ar;
    aic_arena_init(&ar, ar_buf, 4096);
    aic_json_node_t *root = NULL;
    char err[64];
    int too_old = 0;
    if (aic_json_parse(body, (size_t)total, &ar, &root, err, sizeof(err))) {
        const char *ms = NULL;
        size_t mlen = 0;
        if (aic_json_get_str(aic_json_obj_get(root, "min_protocol_version"), &ms, &mlen) && mlen > 0 && mlen < 32) {
            char min_ver[32];
            memcpy(min_ver, ms, mlen);
            min_ver[mlen] = '\0';
            if (aic_protocol_version_label_valid(min_ver) && !aic_protocol_version_at_least(AIC_CONNECT_PROTOCOL_VERSION, min_ver)) {
                ESP_LOGE(TAG, "protocol too old: server requires %s, client is %s — upgrade client firmware", min_ver, AIC_CONNECT_PROTOCOL_VERSION);
                too_old = 1;
            }
        }
    }
    free(ar_buf);
    return too_old;
}

/* ---- Active run table ---- */

static run_slot_t *run_acquire(aic_client_handle_t h, const char *req_id, const char *origin) {
    run_slot_t *found = NULL;
    xSemaphoreTake(h->run_mutex, portMAX_DELAY);
    for (int i = 0; i < MAX_RUN_SLOTS; i++) {
        if (!h->runs[i].used) {
            h->runs[i].used = 1;
            h->runs[i].cancel_flag = 0;
            snprintf(h->runs[i].req_id, sizeof(h->runs[i].req_id), "%s", req_id);
            snprintf(h->runs[i].origin, sizeof(h->runs[i].origin), "%s", origin ? origin : "");
            found = &h->runs[i];
            break;
        }
    }
    xSemaphoreGive(h->run_mutex);
    return found;
}

static void run_release(aic_client_handle_t h, run_slot_t *s) {
    if (!s) return;
    xSemaphoreTake(h->run_mutex, portMAX_DELAY);
    s->used = 0;
    s->cancel_flag = 0;
    xSemaphoreGive(h->run_mutex);
}

static bool run_cancelled_cb(void *ctx) {
    return ((run_slot_t *)ctx)->cancel_flag != 0;
}

static bool handle_cancel_req(aic_client_handle_t h, const char *cancel_id, const char *origin) {
    bool matched = false;
    xSemaphoreTake(h->run_mutex, portMAX_DELAY);
    for (int i = 0; i < MAX_RUN_SLOTS; i++) {
        if (h->runs[i].used && strcmp(h->runs[i].req_id, cancel_id) == 0) {
            if (!origin || h->runs[i].origin[0] == '\0' || strcmp(h->runs[i].origin, origin) == 0) {
                h->runs[i].cancel_flag = 1;
                matched = true;
                break;
            }
        }
    }
    xSemaphoreGive(h->run_mutex);
    return matched;
}

/* ---- Worker execution ---- */

static void respond_fault(aic_client_handle_t h, const char *reply, const char *req_id, const char *code, const char *msg) {
    if (!reply || !reply[0]) return;
    char *resp = (char *)malloc(RESP_JSON_CAP);
    if (!resp) return;
    aic_jw_t jw;
    aic_jw_init(&jw, resp, RESP_JSON_CAP);
    if (aic_build_fault_response(req_id ? req_id : "", code, msg, &jw)) {
        nats_publish(h, reply, NULL, (const uint8_t *)resp, jw.len);
    }
    free(resp);
}

static void process_job(aic_client_handle_t h, job_msg_t *job,
                        uint8_t *arena_buf, char *pre_buf, char *out_buf, char *resp_buf) {
    aic_arena_t arena;
    aic_arena_init(&arena, arena_buf, WORKER_ARENA_CAP);
    aic_jw_t prew;
    aic_jw_init(&prew, pre_buf, PREIMAGE_CAP);
    aic_inbound_req_t req;
    const char *code = NULL;
    char err[256] = {0};

    xSemaphoreTake(h->nonce_mutex, portMAX_DELAY);
    int ok = aic_nats_verify_inbound(job->subject, job->payload, job->len,
                                     h->cred.host_id, h->cred.uid, h->ktool,
                                     clock_now_ms(h), &h->nonces, 1,
                                     &arena, &prew, &req, &code, err, sizeof(err));
    xSemaphoreGive(h->nonce_mutex);

    if (!ok) {
        ESP_LOGW(TAG, "tool req verify rejected: code=%s err=%s", code ? code : "?", err);
        respond_fault(h, job->reply, req.request_id ? req.request_id : "", code ? code : "invalid_argument", err);
        return;
    }

    aic_jw_t jw;
    aic_jw_init(&jw, resp_buf, RESP_JSON_CAP);

    if (strcmp(req.action, "cancel") == 0) {
        bool matched = handle_cancel_req(h, req.cancel_id, req.origin);
        if (!matched) {
            respond_fault(h, job->reply, req.request_id, "not_found", "No active execution");
            return;
        }
        aic_build_cancel_response(req.request_id, &jw);
        if (!jw.failed) nats_publish(h, job->reply, NULL, (const uint8_t *)resp_buf, jw.len);
        return;
    }

    if (req.scope != NULL && strcmp(req.scope, "fs") == 0 && strcmp(req.action, "fs") != 0) {
        respond_fault(h, job->reply, req.request_id, "permission_denied", "File proxy only permits fs");
        return;
    }
    if (strcmp(req.action, "fs") == 0) {
        respond_fault(h, job->reply, req.request_id, "unsupported", "filesystem is not supported on this device");
        return;
    }

    /* exec */
    if (req.no_sandbox && !req.grant_approved) {
        respond_fault(h, job->reply, req.request_id, "permission_denied", "Unsandboxed execution requires approval");
        return;
    }

    run_slot_t *slot = run_acquire(h, req.request_id, req.origin);
    if (!slot) {
        respond_fault(h, job->reply, req.request_id, "overloaded", "active command table full");
        return;
    }

    aic_exec_outcome_t outcome;
    aic_dispatch_exec(&h->disp, req.script, req.request_id, req.origin,
                      req.stdin_data, req.stdin_len, req.grant_approved,
                      run_cancelled_cb, slot, out_buf, CONFIG_AIC_CLIENT_MAX_REPLY_BYTES, &outcome);
    run_release(h, slot);

    if (outcome.is_fault) {
        aic_build_fault_response(req.request_id, outcome.fault_code ? outcome.fault_code : "internal", outcome.fault_msg, &jw);
    } else {
        aic_build_exec_response(req.request_id, outcome.out_buf, outcome.out_len, outcome.exit_code, outcome.truncated, &jw);
    }
    if (!jw.failed) nats_publish(h, job->reply, NULL, (const uint8_t *)resp_buf, jw.len);
}

static void worker_exit(aic_client_handle_t h) {
    xSemaphoreTake(h->run_mutex, portMAX_DELAY);
    if (h->workers_alive > 0) h->workers_alive--;
    int left = h->workers_alive;
    xSemaphoreGive(h->run_mutex);
    if (left == 0) xEventGroupSetBits(h->events, EV_WORKERS_DONE);
    /* The parent reaps the suspended task during destroy/restart; never self-delete. */
    vTaskSuspend(NULL);
}

static void worker_task(void *arg) {
    aic_client_handle_t h = (aic_client_handle_t)arg;
    uint8_t *arena_buf = (uint8_t *)xmem(WORKER_ARENA_CAP);
    char *pre_buf = (char *)xmem(PREIMAGE_CAP);
    char *out_buf = (char *)xmem(CONFIG_AIC_CLIENT_MAX_REPLY_BYTES);
    char *resp_buf = (char *)xmem(RESP_JSON_CAP);
    if (!arena_buf || !pre_buf || !out_buf || !resp_buf) {
        ESP_LOGE(TAG, "worker buffer allocation failed");
        free(arena_buf);
        free(pre_buf);
        free(out_buf);
        free(resp_buf);
        worker_exit(h);
        return;
    }
    while (!(xEventGroupGetBits(h->events) & EV_STOP)) {
        job_msg_t job;
        if (xQueueReceive(h->job_q, &job, pdMS_TO_TICKS(500)) == pdTRUE) {
            process_job(h, &job, arena_buf, pre_buf, out_buf, resp_buf);
            free(job.payload);
        }
    }
    free(arena_buf);
    free(pre_buf);
    free(out_buf);
    free(resp_buf);
    worker_exit(h);
}

/* ---- NATS stream callbacks (run on WS client task) ---- */

static void on_nats_ping(void *u) {
    aic_client_handle_t h = (aic_client_handle_t)u;
    nats_send_simple(h, "PONG");
}

static void on_nats_pong(void *u) {
    aic_client_handle_t h = (aic_client_handle_t)u;
    xEventGroupSetBits(h->events, EV_NATS_PONG);
}

static void on_nats_err(const char *e, size_t n, void *u) {
    aic_client_handle_t h = (aic_client_handle_t)u;
    size_t m = n < sizeof(h->last_err) - 1 ? n : sizeof(h->last_err) - 1;
    memcpy(h->last_err, e, m);
    h->last_err[m] = '\0';
    ESP_LOGW(TAG, "NATS -ERR: %s", h->last_err);
    xEventGroupSetBits(h->events, EV_NATS_ERR);
}

static void on_nats_msg(const char *subject, const char *reply,
                        const uint8_t *payload, size_t payload_len, void *u) {
    aic_client_handle_t h = (aic_client_handle_t)u;
    size_t sl = strlen(subject);
    const char *suf = ".tools.req";
    size_t sufl = 10;
    if (sl < sufl || strcmp(subject + sl - sufl, suf) != 0) {
        /* ignore rtc.in etc. — embedded client uses NATS transport only */
        return;
    }
    if (payload_len > CONFIG_AIC_CLIENT_MAX_REQUEST_BYTES) {
        ESP_LOGW(TAG, "dropping oversized tool payload %u", (unsigned)payload_len);
        return;
    }
    job_msg_t job;
    memset(&job, 0, sizeof(job));
    snprintf(job.subject, sizeof(job.subject), "%s", subject);
    snprintf(job.reply, sizeof(job.reply), "%s", reply ? reply : "");
    job.payload = (char *)malloc(payload_len + 1);
    if (!job.payload) return;
    memcpy(job.payload, payload, payload_len);
    job.payload[payload_len] = '\0';
    job.len = payload_len;
    if (xQueueSend(h->job_q, &job, 0) != pdTRUE) {
        ESP_LOGW(TAG, "job queue full, dropping request");
        free(job.payload);
    }
}

static void ws_event_handler(void *arg, esp_event_base_t base, int32_t event_id, void *event_data) {
    aic_client_handle_t h = (aic_client_handle_t)arg;
    (void)base;
    switch (event_id) {
        case WEBSOCKET_EVENT_CONNECTED:
            xSemaphoreTake(h->tx_mutex, portMAX_DELAY);
            h->ws_open = true;
            xSemaphoreGive(h->tx_mutex);
            ESP_LOGI(TAG, "websocket connected");
            xEventGroupSetBits(h->events, EV_WS_CONNECTED);
            break;
        case WEBSOCKET_EVENT_DISCONNECTED:
        case WEBSOCKET_EVENT_CLOSED:
            xSemaphoreTake(h->tx_mutex, portMAX_DELAY);
            h->ws_open = false;
            xSemaphoreGive(h->tx_mutex);
            ESP_LOGW(TAG, "websocket disconnected/closed");
            xEventGroupSetBits(h->events, EV_WS_DISCONNECT);
            break;
        case WEBSOCKET_EVENT_ERROR: {
            esp_websocket_event_data_t *d = (esp_websocket_event_data_t *)event_data;
            if (d && d->data_ptr && d->data_len < 120) {
                memcpy(h->last_err, d->data_ptr, (size_t)d->data_len);
                h->last_err[d->data_len] = '\0';
            }
            ESP_LOGW(TAG, "websocket error");
            xEventGroupSetBits(h->events, EV_WS_DISCONNECT);
            break;
        }
        case WEBSOCKET_EVENT_DATA: {
            esp_websocket_event_data_t *d = (esp_websocket_event_data_t *)event_data;
            if (!d || !d->data_ptr || d->data_len <= 0) break;
            if (d->op_code != 0 && d->op_code != 1 && d->op_code != 2) break; /* skip ws ping/pong/close frames */
            if (!aic_nats_stream_feed(&h->nats, (const uint8_t *)d->data_ptr, (size_t)d->data_len)) {
                ESP_LOGE(TAG, "NATS stream framing error");
                xEventGroupSetBits(h->events, EV_WS_DISCONNECT);
            }
            break;
        }
        default:
            break;
    }
}

/* ---- supervisor task ---- */

static void close_ws(aic_client_handle_t h) {
    xSemaphoreTake(h->tx_mutex, portMAX_DELAY);
    h->ws_open = false;
    xSemaphoreGive(h->tx_mutex);
    if (h->ws) {
        esp_websocket_client_stop(h->ws);
        esp_websocket_client_destroy(h->ws);
        h->ws = NULL;
    }
}

static void reconnect_sleep(aic_client_handle_t h, int backoff_ms) {
    int jitter = (int)(esp_random() % 800);
    xEventGroupWaitBits(h->events, EV_STOP, pdFALSE, pdFALSE, pdMS_TO_TICKS(backoff_ms + jitter));
}

static void sup_task(void *arg) {
    aic_client_handle_t h = (aic_client_handle_t)arg;
    int backoff_ms = 2000;
    int consecutive_auth_fails = 0;

    for (;;) {
        if (xEventGroupGetBits(h->events) & EV_STOP) break;

        /* Purge stale queued jobs from previous connection before reconnecting */
        for (;;) {
            job_msg_t stale;
            if (xQueueReceive(h->job_q, &stale, 0) != pdTRUE) break;
            free(stale.payload);
        }
        set_state(h, AIC_CLIENT_SYNCING_CLOCK, NULL);
        if (!h->clock_offset_set || mono_ms() - h->last_clock_sync_mono_ms > 30LL * 60LL * 1000LL) {
            clock_sync_once(h);
        }

        close_ws(h);
        h->nats.start = 0;
        h->nats.end = 0;
        h->nats.broken = 0;
        esp_websocket_client_config_t wcfg = {
            .uri = h->wss_url,
            .disable_auto_reconnect = true,
            .buffer_size = 8192,
            .task_stack = 8192,
            .task_prio = 5,
            .network_timeout_ms = 10000,
            .ping_interval_sec = 30,
            .pingpong_timeout_sec = 60,
            .user_context = h,
        };
        if (h->cert_pem) wcfg.cert_pem = h->cert_pem;
        else wcfg.crt_bundle_attach = esp_crt_bundle_attach;

        h->ws = esp_websocket_client_init(&wcfg);
        if (!h->ws) {
            set_state(h, AIC_CLIENT_RECONNECTING, "ws init failed");
            reconnect_sleep(h, backoff_ms);
            backoff_ms = backoff_ms * 2 > 60000 ? 60000 : backoff_ms * 2;
            continue;
        }
        esp_websocket_register_events(h->ws, WEBSOCKET_EVENT_ANY, ws_event_handler, h);
        xEventGroupClearBits(h->events, EV_WS_CONNECTED | EV_WS_DISCONNECT | EV_NATS_PONG | EV_NATS_ERR);
        set_state(h, AIC_CLIENT_CONNECTING, NULL);
        if (esp_websocket_client_start(h->ws) != ESP_OK) {
            close_ws(h);
            set_state(h, AIC_CLIENT_RECONNECTING, "ws start failed");
            reconnect_sleep(h, backoff_ms);
            backoff_ms = backoff_ms * 2 > 60000 ? 60000 : backoff_ms * 2;
            continue;
        }

        EventBits_t bits = xEventGroupWaitBits(h->events, EV_WS_CONNECTED | EV_WS_DISCONNECT | EV_STOP,
                                               pdFALSE, pdFALSE, pdMS_TO_TICKS(20000));
        if ((bits & EV_STOP) || !(bits & EV_WS_CONNECTED)) {
            close_ws(h);
            if (bits & EV_STOP) break;
            set_state(h, AIC_CLIENT_RECONNECTING, "ws connect timeout/fail");
            reconnect_sleep(h, backoff_ms);
            backoff_ms = backoff_ms * 2 > 60000 ? 60000 : backoff_ms * 2;
            continue;
        }

        /* Send NATS CONNECT + PING */
        set_state(h, AIC_CLIENT_AUTHENTICATING, NULL);
        {
            char *cbuf = (char *)malloc(strlen(h->cred.auth_token) + 256);
            if (!cbuf) { close_ws(h); continue; }
            char connect_name[128];
            if (aic_nats_format_connect_name(connect_name, sizeof(connect_name), h->cred.host_id) == 0) {
                free(cbuf);
                set_state(h, AIC_CLIENT_RECONNECTING, "invalid connect name");
                continue;
            }
            int cn = aic_nats_build_connect(cbuf, strlen(h->cred.auth_token) + 256, connect_name, h->cred.auth_token);
            if (cn > 0) nats_send_bytes(h, (const uint8_t *)cbuf, (size_t)cn);
            free(cbuf);
            nats_send_simple(h, "PING");
        }

        bits = xEventGroupWaitBits(h->events, EV_NATS_PONG | EV_NATS_ERR | EV_WS_DISCONNECT | EV_STOP,
                                   pdFALSE, pdFALSE, pdMS_TO_TICKS(15000));
        if (bits & (EV_WS_DISCONNECT | EV_STOP)) {
            close_ws(h);
            if (bits & EV_STOP) break;
            set_state(h, AIC_CLIENT_RECONNECTING, "disconnected during auth");
            reconnect_sleep(h, backoff_ms);
            backoff_ms = backoff_ms * 2 > 60000 ? 60000 : backoff_ms * 2;
            continue;
        }
        if (!(bits & EV_NATS_PONG) || (bits & EV_NATS_ERR)) {
            close_ws(h);
            if ((bits & EV_NATS_ERR) && (strstr(h->last_err, AIC_PROTOCOL_UPGRADE_MARKER) != NULL || check_protocol_upgrade_required(h))) {
                set_state(h, AIC_CLIENT_UPGRADE_REQUIRED, "protocol too old; please upgrade client firmware");
                reconnect_sleep(h, 60000);
                continue;
            }
            if (bits & EV_NATS_ERR) consecutive_auth_fails++;
            bool cred_bad = consecutive_auth_fails >= 3;
            if (cred_bad) set_state(h, AIC_CLIENT_CREDENTIAL_INVALID, h->last_err);
            else set_state(h, AIC_CLIENT_RECONNECTING, bits & EV_NATS_ERR ? h->last_err : "auth timeout");
            reconnect_sleep(h, cred_bad ? 30000 : backoff_ms);
            if (backoff_ms < 60000) backoff_ms = backoff_ms * 2 > 60000 ? 60000 : backoff_ms * 2;
            continue;
        }

        /* NATS connected & authenticated: SUB 精确 tools.req + caps + presence */
        {
            char subj[160];
            snprintf(subj, sizeof(subj), "u.%s.hdn.%s.tools.req", h->cred.uid, h->cred.host_id);
            char sbuf[192];
            int sn = aic_nats_build_sub(sbuf, sizeof(sbuf), subj, 1);
            if (sn > 0) nats_send_bytes(h, (const uint8_t *)sbuf, (size_t)sn);
        }
        publish_caps_presence(h);
        publish_caps_presence(h); /* twice like desktop pod, avoids online-before-subscribe race */
        consecutive_auth_fails = 0;
        backoff_ms = 2000;
        set_state(h, AIC_CLIENT_ONLINE, NULL);

        int64_t last_hb = mono_ms();
        for (;;) {
            int64_t elapsed_hb = mono_ms() - last_hb;
            int64_t rem_hb = (int64_t)CONFIG_AIC_CLIENT_HEARTBEAT_SEC * 1000LL - elapsed_hb;
            if (rem_hb < 100) rem_hb = 100;
            if (rem_hb > 20000) rem_hb = 20000;
            EventBits_t w = xEventGroupWaitBits(h->events, EV_WS_DISCONNECT | EV_STOP,
                                                pdFALSE, pdFALSE, pdMS_TO_TICKS((uint32_t)rem_hb));
            if (w & (EV_WS_DISCONNECT | EV_STOP)) break;
            int64_t now = mono_ms();
            if (now - last_hb >= (int64_t)CONFIG_AIC_CLIENT_HEARTBEAT_SEC * 1000LL) {
                publish_heartbeat_only(h);
                last_hb = now;
            }
            if (now - h->last_clock_sync_mono_ms > 30LL * 60LL * 1000LL) {
                clock_sync_once(h);
            }
        }
        close_ws(h);
        if (xEventGroupGetBits(h->events) & EV_STOP) break;
        set_state(h, AIC_CLIENT_RECONNECTING, "connection lost");
        reconnect_sleep(h, 2000);
    }

    close_ws(h);
    set_state(h, AIC_CLIENT_STOPPED, NULL);
    h->started = false;
    h->sup_exited = true;
    vTaskSuspend(NULL);
}

/* Reap only tasks that have exited and suspended. Called before a restart and by destroy. */
static void reap_tasks(aic_client_handle_t h) {
    if (h->sup_exited && h->sup_task) {
        vTaskDelete(h->sup_task);
        h->sup_task = NULL;
    }
    if (h->workers_alive == 0) {
        for (int i = 0; i < CONFIG_AIC_CLIENT_WORKERS; i++) {
            if (h->workers[i]) {
                vTaskDelete(h->workers[i]);
                h->workers[i] = NULL;
            }
        }
    }
}

/* ---- public API ---- */

esp_err_t aic_client_init(const aic_client_config_t *cfg, aic_client_handle_t *out) {
    if (!cfg || !out || !cfg->server_url || !cfg->credential) return ESP_ERR_INVALID_ARG;
    struct aic_client *h = (struct aic_client *)calloc(1, sizeof(*h));
    if (!h) return ESP_ERR_NO_MEM;
    h->clock_mux = (portMUX_TYPE)portMUX_INITIALIZER_UNLOCKED;

    h->server_url = strdup(cfg->server_url);
    h->credential = strdup(cfg->credential);
    if (!h->server_url || !h->credential) { aic_client_destroy(h); return ESP_ERR_NO_MEM; }

    if (!aic_creds_parse(h->credential, &h->cred, h->cred_buf, sizeof(h->cred_buf))) {
        aic_client_destroy(h);
        return ESP_ERR_INVALID_ARG;
    }
    if (!aic_derive_ktool_b64(h->cred.secret, h->cred.secret_len, h->cred.host_id, h->ktool)) {
        aic_client_destroy(h);
        return ESP_ERR_INVALID_ARG;
    }

    char wss[1024];
    if (!aic_client_derive_nats_url(h->server_url, wss, sizeof(wss))) {
        aic_client_destroy(h);
        return ESP_ERR_INVALID_ARG;
    }
    h->wss_url = strdup(wss);
    h->time_url = derive_http_url(h->server_url, "/api/time");
    h->protocol_url = derive_http_url(h->server_url, "/api/link/protocol");
    if (!h->wss_url || !h->time_url || !h->protocol_url) { aic_client_destroy(h); return ESP_ERR_NO_MEM; }

    if (cfg->device_name) snprintf(h->device_name, sizeof(h->device_name), "%s", cfg->device_name);
    else snprintf(h->device_name, sizeof(h->device_name), "esp32-%s", h->cred.host_id + 30);
    snprintf(h->device_type, sizeof(h->device_type), "%s", cfg->device_type ? cfg->device_type : "esp32");
    snprintf(h->client_version, sizeof(h->client_version), "%s", cfg->client_version ? cfg->client_version : CONFIG_AIC_CLIENT_DEFAULT_VERSION);
    h->cert_pem = cfg->cert_pem;
    h->on_state = cfg->on_state;
    h->on_state_user = cfg->on_state_user;
    h->state = AIC_CLIENT_STOPPED;

    h->events = xEventGroupCreate();
    h->job_q = xQueueCreate(CONFIG_AIC_CLIENT_JOB_QUEUE_CAP, sizeof(job_msg_t));
    h->tx_mutex = xSemaphoreCreateMutex();
    h->disp_mutex = xSemaphoreCreateMutex();
    h->run_mutex = xSemaphoreCreateMutex();
    h->nonce_mutex = xSemaphoreCreateMutex();
    h->rx_stream_buf = (uint8_t *)xmem(RX_STREAM_CAP);
    h->tx_buf = (char *)xmem(TX_FRAME_CAP);
    if (!h->events || !h->job_q || !h->tx_mutex || !h->disp_mutex || !h->run_mutex ||
        !h->nonce_mutex || !h->rx_stream_buf || !h->tx_buf) {
        aic_client_destroy(h);
        return ESP_ERR_NO_MEM;
    }

    aic_nats_cbs_t cbs = {
        .on_info = NULL,
        .on_ping = on_nats_ping,
        .on_pong = on_nats_pong,
        .on_msg = on_nats_msg,
        .on_err = on_nats_err,
    };
    aic_nats_stream_init(&h->nats, h->rx_stream_buf, RX_STREAM_CAP, CONFIG_AIC_CLIENT_MAX_REQUEST_BYTES, &cbs, h);

    aic_dispatcher_init(&h->disp);
    *out = h;
    return ESP_OK;
}

esp_err_t aic_client_register_cmd(aic_client_handle_t h, const aic_cmd_entry_t *cmd) {
    if (!h || !cmd) return ESP_ERR_INVALID_ARG;
    xSemaphoreTake(h->disp_mutex, portMAX_DELAY);
    int ok = aic_cmd_register(&h->disp, cmd);
    xSemaphoreGive(h->disp_mutex);
    return ok ? ESP_OK : ESP_ERR_INVALID_ARG;
}

esp_err_t aic_client_start(aic_client_handle_t h) {
    if (!h) return ESP_ERR_INVALID_ARG;
    if (!h->started && h->workers_alive > 0) return ESP_ERR_INVALID_STATE;
    if (!h->started) reap_tasks(h);
    if (h->started) return ESP_OK;
    h->started = true;
    h->sup_exited = false;
    xEventGroupClearBits(h->events, EV_STOP);
    if (xTaskCreateWithCaps(sup_task, "aic_sup", CONFIG_AIC_CLIENT_SUP_STACK, h, 5, &h->sup_task,
                            MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) != pdPASS) {
        h->started = false;
        return ESP_ERR_NO_MEM;
    }
    xEventGroupClearBits(h->events, EV_WORKERS_DONE);
    h->workers_alive = CONFIG_AIC_CLIENT_WORKERS;
    for (int i = 0; i < CONFIG_AIC_CLIENT_WORKERS; i++) {
        /* Worker executes sysinfo/flash and board/NVS commands: its stack must stay
         * internal for cache-disabled paths. Only the network supervisor uses PSRAM. */
        if (xTaskCreate(worker_task, "aic_worker", CONFIG_AIC_CLIENT_WORKER_STACK, h, 5, &h->workers[i]) != pdPASS) {
            ESP_LOGE(TAG, "worker task create failed");
            h->workers_alive--;
        }
    }
    if (h->workers_alive == 0) {
        xEventGroupSetBits(h->events, EV_WORKERS_DONE);
        xEventGroupSetBits(h->events, EV_STOP);
        return ESP_ERR_NO_MEM;
    }
    return ESP_OK;
}

esp_err_t aic_client_stop(aic_client_handle_t h) {
    if (!h) return ESP_ERR_INVALID_ARG;
    xEventGroupSetBits(h->events, EV_STOP);
    /* Workers are daemon loops that finish current job; supervisor closes WS and marks stopped. */
    return ESP_OK;
}

esp_err_t aic_client_destroy(aic_client_handle_t h) {
    if (!h) return ESP_OK;
    if (h->events) xEventGroupSetBits(h->events, EV_STOP);
    if (h->started && !h->sup_exited) {
        /* supervisor was started and is still running: wait for exit flag */
        for (int i = 0; i < 80 && !h->sup_exited; i++) vTaskDelay(pdMS_TO_TICKS(100));
        if (!h->sup_exited) return ESP_ERR_TIMEOUT;
    }
    if (h->workers_alive > 0) {
        xEventGroupWaitBits(h->events, EV_WORKERS_DONE, pdFALSE, pdFALSE, pdMS_TO_TICKS(8000));
        if (h->workers_alive > 0) return ESP_ERR_TIMEOUT;
    }
    reap_tasks(h);
    free(h->server_url);
    free(h->credential);
    free(h->wss_url);
    free(h->time_url);
    free(h->protocol_url);
    free(h->rx_stream_buf);
    free(h->tx_buf);
    if (h->job_q) {
        job_msg_t leftover;
        while (xQueueReceive(h->job_q, &leftover, 0) == pdTRUE) free(leftover.payload);
        vQueueDelete(h->job_q);
    }
    if (h->events) vEventGroupDelete(h->events);
    if (h->tx_mutex) vSemaphoreDelete(h->tx_mutex);
    if (h->disp_mutex) vSemaphoreDelete(h->disp_mutex);
    if (h->run_mutex) vSemaphoreDelete(h->run_mutex);
    if (h->nonce_mutex) vSemaphoreDelete(h->nonce_mutex);
    free(h);
    return ESP_OK;
}

aic_client_state_t aic_client_state(aic_client_handle_t h) {
    return h ? h->state : AIC_CLIENT_STOPPED;
}

const char *aic_client_host_id(aic_client_handle_t h) {
    return h ? h->cred.host_id : "";
}

int64_t aic_client_epoch_ms(aic_client_handle_t h) {
    if (!h || !h->clock_offset_set) return 0;
    return clock_now_ms(h);
}
