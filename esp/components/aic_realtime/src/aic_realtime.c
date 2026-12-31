#include "aic_realtime.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "freertos/queue.h"
#include "freertos/event_groups.h"
#include "freertos/semphr.h"

#include "esp_log.h"
#include "esp_timer.h"
#include "esp_heap_caps.h"
#include "esp_crt_bundle.h"
#include "esp_http_client.h"
#include "esp_websocket_client.h"

#include "aic_base64.h"
#include "aic_creds.h"
#include "aic_json.h"

static const char *TAG = "aic_realtime";

#define RT_MEM_ERROR(stage) ESP_LOGE(TAG, "%s: internal_free=%u internal_largest=%u psram_free=%u", \
    stage, (unsigned)heap_caps_get_free_size(MALLOC_CAP_8BIT | MALLOC_CAP_INTERNAL), \
    (unsigned)heap_caps_get_largest_free_block(MALLOC_CAP_8BIT | MALLOC_CAP_INTERNAL), \
    (unsigned)heap_caps_get_free_size(MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT))

#define RT_BLK_SAMPLES   2048
#define UP_BLOCKS        16
#define DN_BLOCKS        192
#define TX_JSON_CAP      (32 * 1024)
#define RX_ASM_CAP       CONFIG_AIC_REALTIME_MAX_RX_JSON
#define PCM_SCRATCH_CAP  (128 * 1024)
#define WS_ARENA_CAP     (128 * 1024)

#define EV_WS_CONNECTED (1u << 0)
#define EV_WS_DISCONNECT (1u << 1)
#define EV_RT_READY     (1u << 2)
#define EV_RT_SYNCED    (1u << 3)
#define EV_STOP         (1u << 4)
#define EV_CB_DONE      (1u << 5)
#define EV_CONV_WAKE    (1u << 6)

typedef struct {
    int16_t data[RT_BLK_SAMPLES];
    size_t n;
    int rate;
} pcm_block_t;

typedef struct {
    aic_rt_event_type_t type;
    int sample_rate;
    int out_sample_rate;
    char session_id[64];
    char turn_id[64];
    char text[256];
    char status[32];
} cb_msg_t;

typedef struct {
    StaticEventGroup_t events;
    StaticSemaphore_t tx_mutex;
    StaticSemaphore_t up_sem;
    StaticQueue_t up_free;
    StaticQueue_t up_ready;
    StaticQueue_t dn_free;
    StaticQueue_t dn_ready;
    uint8_t up_free_storage[UP_BLOCKS];
    uint8_t up_ready_storage[UP_BLOCKS];
    uint8_t dn_free_storage[DN_BLOCKS];
    uint8_t dn_ready_storage[DN_BLOCKS];
} rtos_mem_t;

struct aic_realtime {
    char *server_url;
    char *credential;
    char *model;
    char agent_id[128];
    char *voice;
    char *prompt;
    char *cert_pem;

    char *http_origin;   /* http(s)://host[:port][/prefix] */
    char *ws_origin;     /* ws(s)://host[:port][/prefix] */
    char *create_url;    /* http_origin + /api/ai/realtime */
    char *ws_auth_hdr;   /* "Authorization: Bearer <jwt>\r\n" */
    char *bearer;        /* "Bearer <jwt>" */

    char session_id[64];
    int echo_guard_ms;
    volatile bool mic_muted;
    volatile bool conv_enabled;
    volatile int64_t last_audio_out_mono_ms;
    volatile int in_rate;
    volatile int out_rate;

    void (*on_state)(aic_rt_state_t, const char *, void *);
    void (*on_event)(const aic_rt_cb_event_t *, void *);
    void *user;

    volatile aic_rt_state_t state;
    volatile bool started;
    volatile bool mgr_exited;
    volatile int cb_alive;
    volatile uint32_t dn_dropped;

    EventGroupHandle_t events;
    SemaphoreHandle_t tx_mutex;
    QueueHandle_t q_up_free, q_up_ready;
    QueueHandle_t q_dn_free, q_dn_ready;
    QueueHandle_t q_cb;
    uint8_t *q_cb_storage;
    StaticQueue_t *q_cb_struct;
    SemaphoreHandle_t up_sem;
    rtos_mem_t *rtos_mem;

    pcm_block_t up_blocks[UP_BLOCKS];
    pcm_block_t dn_blocks[DN_BLOCKS];

    uint8_t *rx_asm;
    size_t rx_asm_len;
    uint8_t *pcm_scratch;
    uint8_t *ws_arena_mem;
    char *tx_json;

    esp_websocket_client_handle_t ws;
    volatile bool ws_open;

    TaskHandle_t mgr_task;
    TaskHandle_t cb_task;
};

static int64_t mono_ms(void) { return esp_timer_get_time() / 1000LL; }

static void *xmem(size_t n) {
    void *p = heap_caps_malloc(n, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT);
    if (!p) p = heap_caps_malloc(n, MALLOC_CAP_8BIT);
    return p;
}

static void set_state(aic_realtime_handle_t h, aic_rt_state_t st, const char *detail) {
    h->state = st;
    ESP_LOGI(TAG, "state -> %d (%s)", (int)st, detail ? detail : "");
    if (st == AIC_RT_STATE_RECONNECTING) {
        ESP_LOGW(TAG, "heap on reconnect: internal_free=%u internal_max=%u dma_free=%u dma_max=%u",
                 (unsigned)heap_caps_get_free_size(MALLOC_CAP_INTERNAL),
                 (unsigned)heap_caps_get_largest_free_block(MALLOC_CAP_INTERNAL),
                 (unsigned)heap_caps_get_free_size(MALLOC_CAP_DMA),
                 (unsigned)heap_caps_get_largest_free_block(MALLOC_CAP_DMA));
    }
    if (h->on_state) h->on_state(st, detail, h->user);
}

static void copy_bounded(char *dst, size_t cap, const char *s) {
    if (!cap) return;
    if (!s) { dst[0] = '\0'; return; }
    snprintf(dst, cap, "%s", s);
}

static void post_cb(aic_realtime_handle_t h, aic_rt_event_type_t type, const char *text, const char *turn_id, const char *status) {
    if (!h->on_event || !h->q_cb) return;
    cb_msg_t m;
    memset(&m, 0, sizeof(m));
    m.type = type;
    m.sample_rate = h->in_rate;
    m.out_sample_rate = h->out_rate;
    copy_bounded(m.session_id, sizeof(m.session_id), h->session_id);
    copy_bounded(m.turn_id, sizeof(m.turn_id), turn_id);
    copy_bounded(m.text, sizeof(m.text), text);
    copy_bounded(m.status, sizeof(m.status), status);
    if (xQueueSend(h->q_cb, &m, 0) != pdTRUE) {
        /* drop oldest and try once so control signals (done/error) don't starve behind deltas */
        cb_msg_t old;
        if (xQueueReceive(h->q_cb, &old, 0) == pdTRUE) {
            xQueueSend(h->q_cb, &m, 0);
        }
    }
}

static char *dup_or_null(const char *s) {
    return s ? strdup(s) : NULL;
}

/* Derive http(s):// and ws(s):// origin strings from server_url */
static int derive_origins(const char *server_url, char **out_http, char **out_ws) {
    char tmp[1024];
    size_t n = strlen(server_url);
    while (n > 0 && (server_url[n - 1] == '/' || server_url[n - 1] == ' ')) n--;
    if (n >= sizeof(tmp)) return 0;
    memcpy(tmp, server_url, n);
    tmp[n] = '\0';
    char *rest = tmp;
    const char *hs = "https://", *ws = "wss://";
    if (strncmp(rest, "http://", 7) == 0) { hs = "http://"; ws = "ws://"; rest += 7; }
    else if (strncmp(rest, "https://", 8) == 0) { rest += 8; }
    else if (strncmp(rest, "ws://", 5) == 0) { hs = "http://"; ws = "ws://"; rest += 5; }
    else if (strncmp(rest, "wss://", 6) == 0) { hs = "https://"; ws = "wss://"; rest += 6; }
    if (!rest[0]) return 0;
    size_t l1 = strlen(hs) + strlen(rest) + 1;
    size_t l2 = strlen(ws) + strlen(rest) + 1;
    *out_http = malloc(l1);
    *out_ws = malloc(l2);
    if (!*out_http || !*out_ws) { free(*out_http); free(*out_ws); return 0; }
    snprintf(*out_http, l1, "%s%s", hs, rest);
    snprintf(*out_ws, l2, "%s%s", ws, rest);
    return 1;
}

static void flush_dn_locked_pool(aic_realtime_handle_t h) {
    uint8_t idx;
    while (xQueueReceive(h->q_dn_ready, &idx, 0) == pdTRUE) {
        xQueueSend(h->q_dn_free, &idx, 0);
    }
}

static void flush_up_pool(aic_realtime_handle_t h) {
    uint8_t idx;
    while (xQueueReceive(h->q_up_ready, &idx, 0) == pdTRUE) {
        xQueueSend(h->q_up_free, &idx, 0);
    }
}

/* ---- WS send helpers ---- */

static int ws_send_json_locked(aic_realtime_handle_t h, const char *json, size_t len) {
    int sent = -1;
    if (h->ws && h->ws_open && (xEventGroupGetBits(h->events) & EV_WS_CONNECTED)) {
        sent = esp_websocket_client_send_text(h->ws, json, (int)len, pdMS_TO_TICKS(3000));
    }
    return (sent >= 0 && (size_t)sent == len);
}

static int ws_send_json(aic_realtime_handle_t h, const char *json, size_t len) {
    if (xSemaphoreTake(h->tx_mutex, pdMS_TO_TICKS(4000)) != pdTRUE) return 0;
    int ok = ws_send_json_locked(h, json, len);
    xSemaphoreGive(h->tx_mutex);
    return ok;
}

esp_err_t aic_realtime_interrupt(aic_realtime_handle_t h) {
    if (!h) return ESP_ERR_INVALID_ARG;
    aic_realtime_flush_audio(h);
    char buf[256];
    aic_jw_t w;
    aic_jw_init(&w, buf, sizeof(buf));
    if (!aic_rt_build_interrupt(&w, NULL, -1)) return ESP_ERR_NO_MEM;
    return ws_send_json(h, buf, w.len) ? ESP_OK : ESP_ERR_INVALID_STATE;
}

esp_err_t aic_realtime_send_text(aic_realtime_handle_t h, const char *text) {
    if (!h || !text || !text[0]) return ESP_ERR_INVALID_ARG;
    size_t cap = strlen(text) * 2 + 512;
    char *buf = malloc(cap);
    if (!buf) return ESP_ERR_NO_MEM;
    aic_jw_t w;
    aic_jw_init(&w, buf, cap);
    int ok = aic_rt_build_text_submit(&w, text, NULL) && ws_send_json(h, buf, w.len);
    free(buf);
    return ok ? ESP_OK : ESP_ERR_INVALID_STATE;
}

/* ---- Audio queues API ---- */

bool aic_realtime_push_mic_pcm(aic_realtime_handle_t h, const int16_t *pcm, size_t samples) {
    if (!h || !pcm || samples == 0 || h->mic_muted) return false;
    if (h->state != AIC_RT_STATE_ONLINE) return false;
    if (h->echo_guard_ms > 0 && mono_ms() - h->last_audio_out_mono_ms < (int64_t)h->echo_guard_ms) return false;

    size_t off = 0;
    int sent_blocks = 0;
    while (off < samples) {
        uint8_t idx;
        if (xQueueReceive(h->q_up_free, &idx, 0) != pdTRUE) break; /* no free block: drop rest */
        size_t take = samples - off < RT_BLK_SAMPLES ? samples - off : RT_BLK_SAMPLES;
        memcpy(h->up_blocks[idx].data, pcm + off, take * sizeof(int16_t));
        h->up_blocks[idx].n = take;
        h->up_blocks[idx].rate = h->in_rate > 0 ? h->in_rate : 16000;
        if (xQueueSend(h->q_up_ready, &idx, 0) == pdTRUE) {
            xSemaphoreGive(h->up_sem);
            off += take;
            sent_blocks++;
        } else {
            xQueueSend(h->q_up_free, &idx, 0);
            break;
        }
    }
    (void)sent_blocks;
    return off == samples;
}

size_t aic_realtime_read_audio_pcm(aic_realtime_handle_t h, int16_t *out_buf, size_t max_samples,
                                   int *out_sample_rate, uint32_t timeout_ms) {
    if (!h || !out_buf || max_samples == 0) return 0;
    uint8_t idx;
    TickType_t ticks = (timeout_ms == portMAX_DELAY || timeout_ms == 0xFFFFFFFFu) ? portMAX_DELAY : pdMS_TO_TICKS(timeout_ms);
    if (timeout_ms == 0) ticks = 0;
    if (xQueueReceive(h->q_dn_ready, &idx, ticks) != pdTRUE) return 0;
    pcm_block_t *b = &h->dn_blocks[idx];
    size_t n = b->n < max_samples ? b->n : max_samples;
    memcpy(out_buf, b->data, n * sizeof(int16_t));
    int rate = b->rate > 0 ? b->rate : h->out_rate;
    xQueueSend(h->q_dn_free, &idx, 0);
    if (out_sample_rate) *out_sample_rate = rate;
    return n;
}

void aic_realtime_flush_audio(aic_realtime_handle_t h) {
    if (h) flush_dn_locked_pool(h);
}

void aic_realtime_set_conversation_enabled(aic_realtime_handle_t h, bool enabled) {
    if (!h) return;
    h->conv_enabled = enabled;
    if (!enabled) {
        flush_up_pool(h);
        flush_dn_locked_pool(h);
    }
    xEventGroupSetBits(h->events, EV_CONV_WAKE | EV_WS_DISCONNECT);
}

bool aic_realtime_is_conversation_enabled(aic_realtime_handle_t h) {
    return h ? h->conv_enabled : false;
}

void aic_realtime_set_mic_muted(aic_realtime_handle_t h, bool muted) {
    if (h) h->mic_muted = muted;
}
bool aic_realtime_is_mic_muted(aic_realtime_handle_t h) {
    return h ? h->mic_muted : true;
}

void aic_realtime_set_agent(aic_realtime_handle_t h, const char *agent_id) {
    if (!h || !agent_id || !agent_id[0]) return;
    if (xSemaphoreTake(h->tx_mutex, pdMS_TO_TICKS(1000)) == pdTRUE) {
        copy_bounded(h->agent_id, sizeof(h->agent_id), agent_id);
        xSemaphoreGive(h->tx_mutex);
    }
    h->session_id[0] = '\0';
    h->dn_dropped = 0;
    flush_up_pool(h);
    flush_dn_locked_pool(h);
    xEventGroupSetBits(h->events, EV_WS_DISCONNECT);
}

/* ---- WS message handling (WS task thread only) ---- */

static void handle_rt_json(aic_realtime_handle_t h, const char *msg, size_t len) {
    aic_arena_t ar;
    aic_arena_init(&ar, h->ws_arena_mem, WS_ARENA_CAP);
    aic_rt_event_t ev;
    if (!aic_rt_parse_event(msg, len, &ar, &ev)) {
        ESP_LOGW(TAG, "unrecognized WS JSON (%u bytes): %.90s", (unsigned)len, msg);
        return;
    }
    switch (ev.type) {
        case AIC_RT_EV_READY:
            h->in_rate = ev.sample_rate > 0 ? ev.sample_rate : 16000;
            h->out_rate = ev.out_sample_rate > 0 ? ev.out_sample_rate : 24000;
            ESP_LOGI(TAG, "session.ready driver=%s model ready in=%d out=%d", ev.driver ? ev.driver : "?", h->in_rate, h->out_rate);
            xEventGroupSetBits(h->events, EV_RT_READY);
            post_cb(h, AIC_RT_EV_READY, ev.driver, NULL, NULL);
            break;
        case AIC_RT_EV_SYNCED:
            xEventGroupSetBits(h->events, EV_RT_SYNCED);
            post_cb(h, AIC_RT_EV_SYNCED, NULL, NULL, NULL);
            break;
        case AIC_RT_EV_AUDIO: {
            if (!ev.audio || ev.audio_b64_len == 0) break;
            size_t dec_len = 0;
            if (!aic_b64_decode(ev.audio, ev.audio_b64_len, 0, h->pcm_scratch, PCM_SCRATCH_CAP, &dec_len) || dec_len < 2) {
                ESP_LOGW(TAG, "audio base64 decode failed (b64 len=%u)", (unsigned)ev.audio_b64_len);
                break;
            }
            size_t total_samples = dec_len / 2;
            int rate = ev.sample_rate > 0 ? ev.sample_rate : h->out_rate;
            h->last_audio_out_mono_ms = mono_ms();
            size_t off = 0;
            while (off < total_samples) {
                uint8_t idx;
                if (xQueueReceive(h->q_dn_free, &idx, 0) != pdTRUE) {
                    /* Pool full (~16s buffered): backpressure on WS stream so speaker catches up
                     * instead of dropping mid-sentence audio. Only drop after extreme stall. */
                    if (xQueueReceive(h->q_dn_free, &idx, pdMS_TO_TICKS(2000)) != pdTRUE) {
                        h->dn_dropped++;
                        break;
                    }
                }
                size_t take = total_samples - off < RT_BLK_SAMPLES ? total_samples - off : RT_BLK_SAMPLES;
                memcpy(h->dn_blocks[idx].data, h->pcm_scratch + off * sizeof(int16_t), take * sizeof(int16_t));
                h->dn_blocks[idx].n = take;
                h->dn_blocks[idx].rate = rate;
                if (xQueueSend(h->q_dn_ready, &idx, 0) == pdTRUE) off += take;
                else { xQueueSend(h->q_dn_free, &idx, 0); break; }
            }
            break;
        }
        case AIC_RT_EV_TURN_INTERRUPTED:
            ESP_LOGW(TAG, "evt turn.interrupted turn=%s dn_dropped=%u", ev.turn_id ? ev.turn_id : "", (unsigned)h->dn_dropped);
            flush_dn_locked_pool(h);
            post_cb(h, ev.type, NULL, ev.turn_id, ev.status);
            break;
        case AIC_RT_EV_TRANSCRIPT_DELTA:
        case AIC_RT_EV_USER_TRANSCRIPT_FINAL:
        case AIC_RT_EV_USER_TRANSCRIPT_DELTA:
            post_cb(h, ev.type, ev.delta, ev.turn_id, NULL);
            break;
        case AIC_RT_EV_ASSISTANT_DONE:
            ESP_LOGI(TAG, "assistant.done status=%s dn_dropped=%u", ev.status ? ev.status : "", (unsigned)h->dn_dropped);
            post_cb(h, ev.type, NULL, ev.turn_id, ev.status);
            break;
        case AIC_RT_EV_ERROR:
            ESP_LOGW(TAG, "realtime error scope=%s: %s", ev.scope ? ev.scope : "", ev.error ? ev.error : "");
            post_cb(h, ev.type, ev.error, NULL, ev.scope);
            break;
        case AIC_RT_EV_ASSISTANT_STARTED:
            flush_up_pool(h); /* drop pre-playback mic blocks so late uplink can't echo-trigger VAD */
            post_cb(h, ev.type, NULL, ev.turn_id, NULL);
            break;
        case AIC_RT_EV_SPEECH_STARTED:
            ESP_LOGI(TAG, "evt user.speech.started turn=%s", ev.turn_id ? ev.turn_id : "");
            post_cb(h, ev.type, NULL, ev.turn_id, NULL);
            break;
        case AIC_RT_EV_SPEECH_STOPPED:
        case AIC_RT_EV_SESSION_ACCEPTED:
        case AIC_RT_EV_TOOL_STATE:
            post_cb(h, ev.type, NULL, ev.turn_id, NULL);
            break;
        default:
            break;
    }
}

static void ws_event_cb(void *arg, esp_event_base_t base, int32_t id, void *event_data) {
    aic_realtime_handle_t h = (aic_realtime_handle_t)arg;
    (void)base;
    switch (id) {
        case WEBSOCKET_EVENT_CONNECTED:
            xSemaphoreTake(h->tx_mutex, portMAX_DELAY);
            h->ws_open = true;
            xSemaphoreGive(h->tx_mutex);
            xEventGroupSetBits(h->events, EV_WS_CONNECTED);
            break;
        case WEBSOCKET_EVENT_DISCONNECTED:
        case WEBSOCKET_EVENT_CLOSED:
        case WEBSOCKET_EVENT_ERROR:
            if (id != WEBSOCKET_EVENT_ERROR) {
                xSemaphoreTake(h->tx_mutex, portMAX_DELAY);
                h->ws_open = false;
                xSemaphoreGive(h->tx_mutex);
            }
            xEventGroupSetBits(h->events, EV_WS_DISCONNECT);
            break;
        case WEBSOCKET_EVENT_DATA: {
            esp_websocket_event_data_t *d = (esp_websocket_event_data_t *)event_data;
            if (!d || !d->data_ptr || d->data_len <= 0) break;
            if (d->op_code == 8 || d->op_code == 9 || d->op_code == 10) break; /* ws ping/pong/close handled internally */
            size_t off = (d->payload_offset > 0) ? (size_t)d->payload_offset : 0;
            if (off == 0) h->rx_asm_len = 0;
            if (off > RX_ASM_CAP || (size_t)d->data_len > RX_ASM_CAP - off) {
                ESP_LOGE(TAG, "WS message exceeds RX_ASM_CAP (%u)", (unsigned)RX_ASM_CAP);
                h->rx_asm_len = 0;
                xEventGroupSetBits(h->events, EV_WS_DISCONNECT);
                break;
            }
            memcpy(h->rx_asm + off, d->data_ptr, (size_t)d->data_len);
            size_t end_off = off + (size_t)d->data_len;
            if (end_off > h->rx_asm_len) h->rx_asm_len = end_off;
            /* d->fin is the WS FRAME fin flag (true on EVERY chunk of a multi-chunk frame),
             * so never use it alone as completion. Deliver only when this WS frame is fully
             * assembled and FIN=1 (single-frame message complete). */
            if ((d->payload_len > 0 && (size_t)d->payload_len <= end_off) && d->fin) {
                h->rx_asm[end_off] = 0;
                handle_rt_json(h, (char *)h->rx_asm, end_off);
                h->rx_asm_len = 0;
            }
            break;
        }
        default:
            break;
    }
}

static void close_ws(aic_realtime_handle_t h) {
    xSemaphoreTake(h->tx_mutex, portMAX_DELAY);
    h->ws_open = false;
    xSemaphoreGive(h->tx_mutex);
    if (h->ws) {
        esp_websocket_client_stop(h->ws);
        esp_websocket_client_destroy(h->ws);
        h->ws = NULL;
    }
}

/* ---- HTTP create session ---- */

static int http_create_session(aic_realtime_handle_t h) {
    char *body = (char *)malloc(2048);
    if (!body) return 0;
    aic_jw_t w;
    aic_jw_init(&w, body, 2048);
    if (!aic_rt_build_create_body(&w, h->model, h->agent_id, h->voice, h->prompt)) { free(body); return 0; }

    esp_http_client_config_t cfg = {
        .url = h->create_url,
        .method = HTTP_METHOD_POST,
        .timeout_ms = 15000,
        .buffer_size = 4096,
        .buffer_size_tx = 4096,
    };
    if (h->cert_pem) cfg.cert_pem = h->cert_pem;
    else cfg.crt_bundle_attach = esp_crt_bundle_attach;

    esp_http_client_handle_t client = esp_http_client_init(&cfg);
    if (!client) { free(body); return 0; }
    esp_http_client_set_header(client, "Authorization", h->bearer);
    esp_http_client_set_header(client, "Content-Type", "application/json");

    char *resp = (char *)malloc(8192);
    if (!resp) { esp_http_client_cleanup(client); free(body); return 0; }
    int total = 0;
    int status = 0;
    if (esp_http_client_open(client, (int)w.len) == ESP_OK) {
        if (esp_http_client_write(client, body, (int)w.len) >= 0) {
            esp_http_client_fetch_headers(client);
            status = esp_http_client_get_status_code(client);
            for (;;) {
                int r = esp_http_client_read(client, resp + total, 8192 - 1 - total);
                if (r <= 0) break;
                total += r;
                if (total >= 8192 - 1) break;
            }
            resp[total] = '\0';
        }
    }
    esp_http_client_cleanup(client);
    free(body);

    if (status < 200 || status >= 300 || total <= 0) {
        ESP_LOGW(TAG, "POST /api/ai/realtime status=%d body=%.*s", status, total > 300 ? 300 : total, resp);
        free(resp);
        if (status == 400 || status == 404 || status == 422) return -2;
        return 0;
    }
    char new_sid[64];
    int ex_ok = aic_rt_extract_session_id(resp, (size_t)total, h->ws_arena_mem, WS_ARENA_CAP, new_sid, sizeof(new_sid));
    if (!ex_ok) {
        ESP_LOGW(TAG, "create response has no id: %.*s", total > 200 ? 200 : total, resp);
        free(resp);
        return 0;
    }
    free(resp);
    copy_bounded(h->session_id, sizeof(h->session_id), new_sid);
    ESP_LOGI(TAG, "created realtime session %s", new_sid);
    post_cb(h, AIC_RT_EV_SESSION_ACCEPTED, NULL, NULL, NULL);
    return 1;
}

/* ---- Manager task ---- */

static void http_delete_session(aic_realtime_handle_t h) {
    if (!h->session_id[0] || !h->http_origin) return;
    char url[1100];
    snprintf(url, sizeof(url), "%s/api/ai/sessions/%s", h->http_origin, h->session_id);
    esp_http_client_config_t cfg = {
        .url = url, .method = HTTP_METHOD_DELETE, .timeout_ms = 5000,
        .buffer_size = 1024, .buffer_size_tx = 4096,
    };
    if (h->cert_pem) cfg.cert_pem = h->cert_pem;
    else cfg.crt_bundle_attach = esp_crt_bundle_attach;
    esp_http_client_handle_t c = esp_http_client_init(&cfg);
    if (!c) return;
    esp_http_client_set_header(c, "Authorization", h->bearer);
    esp_http_client_perform(c);
    int code = esp_http_client_get_status_code(c);
    ESP_LOGI(TAG, "session exited, DELETE status=%d", code);
    esp_http_client_cleanup(c);
}

static void backoff_wait(aic_realtime_handle_t h, int ms) {
    xEventGroupWaitBits(h->events, EV_STOP | EV_CONV_WAKE, pdFALSE, pdFALSE, pdMS_TO_TICKS(ms));
    xEventGroupClearBits(h->events, EV_CONV_WAKE);
}

static void mgr_task(void *arg) {
    aic_realtime_handle_t h = (aic_realtime_handle_t)arg;
    ESP_LOGI(TAG, "manager task stack free=%u", (unsigned)uxTaskGetStackHighWaterMark(NULL));
    int backoff_ms = 2000;

    for (;;) {
        if (xEventGroupGetBits(h->events) & EV_STOP) break;

        /* Standby: conversation not enabled -> close WS, delete server session, wait for enable. */
        if (!h->conv_enabled) {
            close_ws(h);
            if (h->session_id[0]) {
                http_delete_session(h);
                h->session_id[0] = '\0';
            }
            flush_dn_locked_pool(h);
            flush_up_pool(h);
            if (h->state != AIC_RT_STATE_STOPPED) set_state(h, AIC_RT_STATE_STOPPED, "standby");
            while (!h->conv_enabled) {
                if (xEventGroupGetBits(h->events) & EV_STOP) break;
                xEventGroupWaitBits(h->events, EV_CONV_WAKE | EV_STOP, pdFALSE, pdFALSE, pdMS_TO_TICKS(1000));
                xEventGroupClearBits(h->events, EV_CONV_WAKE);
            }
            xEventGroupClearBits(h->events, EV_CONV_WAKE);
            if (xEventGroupGetBits(h->events) & EV_STOP || !h->conv_enabled) continue;
        }

        if (!h->session_id[0]) {
            set_state(h, AIC_RT_STATE_CREATING_SESSION, NULL);
            int r = http_create_session(h);
            if (!h->conv_enabled) continue; /* disabled mid-request: loop top cleans session */
            if (r != 1) {
                set_state(h, AIC_RT_STATE_RECONNECTING, r == -2 ? "model/param rejected by server" : "session create failed");
                backoff_wait(h, r == -2 ? 10000 : 3000);
                continue;
            }
        }

        char ws_url[1024];
        int un = snprintf(ws_url, sizeof(ws_url), "%s/api/ai/sessions/%s/realtime", h->ws_origin, h->session_id);
        if (un <= 0 || (size_t)un >= sizeof(ws_url)) {
            h->session_id[0] = '\0';
            continue;
        }

        close_ws(h);
        h->rx_asm_len = 0;
        xEventGroupClearBits(h->events, EV_WS_CONNECTED | EV_WS_DISCONNECT | EV_RT_READY | EV_RT_SYNCED);

        esp_websocket_client_config_t wcfg = {
            .uri = ws_url,
            .headers = h->ws_auth_hdr,
            .disable_auto_reconnect = true,
            .buffer_size = 8192,
            .task_stack = 8192,
            .task_prio = 6,
            .network_timeout_ms = 10000,
            .ping_interval_sec = 20,
            .pingpong_timeout_sec = 60,
            .user_context = h,
        };
        if (h->cert_pem) wcfg.cert_pem = h->cert_pem;
        else wcfg.crt_bundle_attach = esp_crt_bundle_attach;

        h->ws = esp_websocket_client_init(&wcfg);
        if (!h->ws) {
            set_state(h, AIC_RT_STATE_RECONNECTING, "ws init failed");
            backoff_wait(h, backoff_ms);
            continue;
        }
        esp_websocket_register_events(h->ws, WEBSOCKET_EVENT_ANY, ws_event_cb, h);
        set_state(h, AIC_RT_STATE_CONNECTING, NULL);
        if (esp_websocket_client_start(h->ws) != ESP_OK) {
            close_ws(h);
            set_state(h, AIC_RT_STATE_RECONNECTING, "ws start failed");
            backoff_wait(h, backoff_ms);
            continue;
        }

        EventBits_t bits = xEventGroupWaitBits(h->events, EV_WS_CONNECTED | EV_WS_DISCONNECT | EV_STOP,
                                               pdFALSE, pdFALSE, pdMS_TO_TICKS(20000));
        if ((bits & (EV_WS_DISCONNECT | EV_STOP)) || !(bits & EV_WS_CONNECTED) || !h->conv_enabled) {
            close_ws(h);
            if (bits & EV_STOP) break;
            if (!h->conv_enabled) continue;
            set_state(h, AIC_RT_STATE_RECONNECTING, "ws handshake failed");
            backoff_wait(h, backoff_ms);
            if (backoff_ms < 20000) backoff_ms *= 2;
            continue;
        }

        /* Wait until session.ready AND session.synced arrive (or disconnect/stop/timeout).
         * Must use xWaitForAllBits=pdFALSE here: DISCONNECT/STOP are in the mask and never
         * coexist with READY+SYNCED on a healthy link. */
        int64_t ready_wait_start = mono_ms();
        for (;;) {
            bits = xEventGroupGetBits(h->events);
            if (((bits & (EV_RT_READY | EV_RT_SYNCED)) == (EV_RT_READY | EV_RT_SYNCED)) ||
                (bits & (EV_WS_DISCONNECT | EV_STOP)) || !h->conv_enabled ||
                mono_ms() - ready_wait_start >= 20000LL) {
                break;
            }
            xEventGroupWaitBits(h->events, EV_RT_READY | EV_RT_SYNCED | EV_WS_DISCONNECT | EV_STOP,
                                pdFALSE, pdFALSE, pdMS_TO_TICKS(500));
        }
        bool got_ready = ((bits & (EV_RT_READY | EV_RT_SYNCED)) == (EV_RT_READY | EV_RT_SYNCED)) && !(bits & (EV_WS_DISCONNECT | EV_STOP)) && h->conv_enabled;
        if (!got_ready) {
            close_ws(h);
            if (bits & EV_STOP) break;
            if (!h->conv_enabled) continue;
            set_state(h, AIC_RT_STATE_RECONNECTING, "native session not ready (check model/upstream)");
            backoff_wait(h, backoff_ms);
            if (backoff_ms < 20000) backoff_ms *= 2;
            continue;
        }

        backoff_ms = 2000;
        set_state(h, AIC_RT_STATE_ONLINE, h->session_id);

        int64_t last_ping = mono_ms();
        while (!(xEventGroupGetBits(h->events) & (EV_STOP | EV_WS_DISCONNECT)) && h->conv_enabled) {
            if (xSemaphoreTake(h->up_sem, pdMS_TO_TICKS(500)) == pdTRUE) {
                int budget = 4;
                while (budget-- > 0) {
                    uint8_t idx;
                    if (xQueueReceive(h->q_up_ready, &idx, 0) != pdTRUE) break;
                    pcm_block_t *b = &h->up_blocks[idx];
                    int ok = 0;
                    if (xSemaphoreTake(h->tx_mutex, pdMS_TO_TICKS(3000)) == pdTRUE) {
                        aic_jw_t w;
                        aic_jw_init(&w, h->tx_json, TX_JSON_CAP);
                        if (aic_rt_build_audio_append(&w, b->data, b->n, b->rate)) {
                            ok = ws_send_json_locked(h, h->tx_json, w.len);
                        }
                        xSemaphoreGive(h->tx_mutex);
                    }
                    xQueueSend(h->q_up_free, &idx, 0);
                    if (!ok) ESP_LOGW(TAG, "uplink audio send failed");
                }
            }
            int64_t now = mono_ms();
            if (now - last_ping >= 20000LL) {
                char pbuf[32];
                aic_jw_t pw;
                aic_jw_init(&pw, pbuf, sizeof(pbuf));
                aic_rt_build_ping(&pw);
                ws_send_json(h, pbuf, pw.len);
                last_ping = now;
            }
        }

        close_ws(h);
        flush_dn_locked_pool(h);
        if (xEventGroupGetBits(h->events) & EV_STOP) break;
        if (!h->conv_enabled) continue;
        set_state(h, AIC_RT_STATE_RECONNECTING, "ws disconnected");
        backoff_wait(h, 2000);
    }

    close_ws(h);
    set_state(h, AIC_RT_STATE_STOPPED, NULL);
    h->started = false;
    h->mgr_exited = true;
    // PSRAM 栈不能走自删路径：挂起等待 aic_realtime_destroy 在父任务中删除。
    for (;;) vTaskSuspend(NULL);
}

static void cb_task(void *arg) {
    aic_realtime_handle_t h = (aic_realtime_handle_t)arg;
    ESP_LOGI(TAG, "callback task stack free=%u", (unsigned)uxTaskGetStackHighWaterMark(NULL));
    while (!(xEventGroupGetBits(h->events) & EV_STOP)) {
        cb_msg_t m;
        if (xQueueReceive(h->q_cb, &m, pdMS_TO_TICKS(300)) == pdTRUE) {
            if (h->on_event) {
                aic_rt_cb_event_t e;
                memset(&e, 0, sizeof(e));
                e.type = m.type;
                e.sample_rate = m.sample_rate;
                e.out_sample_rate = m.out_sample_rate;
                copy_bounded(e.session_id, sizeof(e.session_id), m.session_id);
                copy_bounded(e.turn_id, sizeof(e.turn_id), m.turn_id);
                copy_bounded(e.text, sizeof(e.text), m.text);
                copy_bounded(e.status, sizeof(e.status), m.status);
                h->on_event(&e, h->user);
            }
        }
    }
    h->cb_alive = 0;
    xEventGroupSetBits(h->events, EV_CB_DONE);
    for (;;) vTaskSuspend(NULL);
}

/* ---- Public lifecycle ---- */

esp_err_t aic_realtime_init(const aic_realtime_config_t *cfg, aic_realtime_handle_t *out) {
    if (!cfg || !out || !cfg->server_url || !cfg->credential || !cfg->model || !cfg->model[0]) return ESP_ERR_INVALID_ARG;
    struct aic_realtime *h = calloc(1, sizeof(*h));
    if (!h) {
        RT_MEM_ERROR("realtime object allocation failed");
        return ESP_ERR_NO_MEM;
    }

    aic_creds_t dc;
    char *cbuf = malloc(4096);
    if (!cbuf) {
        RT_MEM_ERROR("credential buffer allocation failed");
        free(h);
        return ESP_ERR_NO_MEM;
    }
    if (!aic_creds_parse(cfg->credential, &dc, cbuf, 4096)) { free(cbuf); free(h); return ESP_ERR_INVALID_ARG; }

    size_t bsz = dc.auth_token_len + 16;
    h->bearer = malloc(bsz);
    h->ws_auth_hdr = malloc(dc.auth_token_len + 32);
    if (!h->bearer || !h->ws_auth_hdr) {
        RT_MEM_ERROR("authorization allocation failed");
        free(cbuf);
        aic_realtime_destroy(h);
        return ESP_ERR_NO_MEM;
    }
    snprintf(h->bearer, bsz, "Bearer %s", dc.auth_token);
    snprintf(h->ws_auth_hdr, dc.auth_token_len + 32, "Authorization: %s\r\n", h->bearer);
    free(cbuf);

    h->server_url = strdup(cfg->server_url);
    h->credential = strdup(cfg->credential);
    h->model = strdup(cfg->model);
    copy_bounded(h->agent_id, sizeof(h->agent_id), cfg->agent_id ? cfg->agent_id : "");
    h->voice = dup_or_null(cfg->voice);
    h->prompt = dup_or_null(cfg->prompt);
    h->cert_pem = dup_or_null(cfg->cert_pem);
    if (cfg->session_id && cfg->session_id[0]) copy_bounded(h->session_id, sizeof(h->session_id), cfg->session_id);

    if (!h->server_url || !h->credential || !h->model ||
        !derive_origins(cfg->server_url, &h->http_origin, &h->ws_origin)) {
        RT_MEM_ERROR("origin allocation failed");
        aic_realtime_destroy(h);
        return ESP_ERR_NO_MEM;
    }
    size_t cl = strlen(h->http_origin) + 32;
    h->create_url = malloc(cl);
    if (!h->create_url) {
        RT_MEM_ERROR("create URL allocation failed");
        aic_realtime_destroy(h);
        return ESP_ERR_NO_MEM;
    }
    snprintf(h->create_url, cl, "%s/api/ai/realtime", h->http_origin);

    h->echo_guard_ms = cfg->echo_guard_ms >= 0 ? cfg->echo_guard_ms : 400;
    h->on_state = cfg->on_state;
    h->on_event = cfg->on_event;
    h->user = cfg->user;
    h->state = AIC_RT_STATE_STOPPED;
    h->conv_enabled = false;
    h->in_rate = 16000;
    h->out_rate = 24000;

    /* All remaining RTOS control blocks and queue storage live in PSRAM too.
     * Dynamic RTOS objects otherwise exhaust internal RAM after NATS + BLE start. */
    h->rtos_mem = xmem(sizeof(*h->rtos_mem));
    if (h->rtos_mem) {
        h->events = xEventGroupCreateStatic(&h->rtos_mem->events);
        h->tx_mutex = xSemaphoreCreateMutexStatic(&h->rtos_mem->tx_mutex);
        h->up_sem = xSemaphoreCreateCountingStatic(UP_BLOCKS, 0, &h->rtos_mem->up_sem);
        h->q_up_free = xQueueCreateStatic(UP_BLOCKS, sizeof(uint8_t), h->rtos_mem->up_free_storage, &h->rtos_mem->up_free);
        h->q_up_ready = xQueueCreateStatic(UP_BLOCKS, sizeof(uint8_t), h->rtos_mem->up_ready_storage, &h->rtos_mem->up_ready);
        h->q_dn_free = xQueueCreateStatic(DN_BLOCKS, sizeof(uint8_t), h->rtos_mem->dn_free_storage, &h->rtos_mem->dn_free);
        h->q_dn_ready = xQueueCreateStatic(DN_BLOCKS, sizeof(uint8_t), h->rtos_mem->dn_ready_storage, &h->rtos_mem->dn_ready);
    }
    // 32 条 cb_msg 约 15KB，动态 xQueueCreate 在 BLE 开启后无法从内部 RAM
    // 找到连续块。静态队列的存储和控制块放 PSRAM，不缩小事件容量。
    h->q_cb_storage = xmem(32 * sizeof(cb_msg_t));
    h->q_cb_struct = xmem(sizeof(StaticQueue_t));
    if (h->q_cb_storage && h->q_cb_struct) {
        h->q_cb = xQueueCreateStatic(32, sizeof(cb_msg_t), h->q_cb_storage, h->q_cb_struct);
    }

    h->rx_asm = xmem(RX_ASM_CAP + 1);
    h->pcm_scratch = xmem(PCM_SCRATCH_CAP);
    h->ws_arena_mem = xmem(WS_ARENA_CAP);
    h->tx_json = xmem(TX_JSON_CAP);

    if (!h->rtos_mem || !h->events || !h->tx_mutex || !h->up_sem || !h->q_up_free || !h->q_up_ready ||
        !h->q_dn_free || !h->q_dn_ready || !h->q_cb || !h->q_cb_storage || !h->q_cb_struct ||
        !h->rx_asm || !h->pcm_scratch ||
        !h->ws_arena_mem || !h->tx_json) {
        RT_MEM_ERROR("event queue or audio buffer allocation failed");
        ESP_LOGE(TAG, "events=%p tx_mutex=%p up_sem=%p up_free=%p up_ready=%p dn_free=%p dn_ready=%p cb=%p rx=%p scratch=%p arena=%p tx_json=%p",
                 h->events, h->tx_mutex, h->up_sem, h->q_up_free, h->q_up_ready, h->q_dn_free,
                 h->q_dn_ready, h->q_cb, h->rx_asm, h->pcm_scratch, h->ws_arena_mem, h->tx_json);
        aic_realtime_destroy(h);
        return ESP_ERR_NO_MEM;
    }

    for (int i = 0; i < UP_BLOCKS; i++) {
        uint8_t idx = (uint8_t)i;
        xQueueSend(h->q_up_free, &idx, 0);
    }
    for (int i = 0; i < DN_BLOCKS; i++) {
        uint8_t idx = (uint8_t)i;
        xQueueSend(h->q_dn_free, &idx, 0);
    }

    *out = h;
    return ESP_OK;
}

esp_err_t aic_realtime_start(aic_realtime_handle_t h) {
    if (!h) return ESP_ERR_INVALID_ARG;
    if (h->started) return ESP_OK;
    h->started = true;
    h->mgr_exited = false;
    h->cb_alive = 1;
    xEventGroupClearBits(h->events, EV_STOP | EV_CB_DONE);
    if (xTaskCreateWithCaps(mgr_task, "aic_rt_mgr", CONFIG_AIC_REALTIME_TASK_STACK, h, 5, &h->mgr_task,
                            MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) != pdPASS) {
        RT_MEM_ERROR("manager task creation failed");
        h->started = false;
        h->cb_alive = 0;
        return ESP_ERR_NO_MEM;
    }
    if (xTaskCreateWithCaps(cb_task, "aic_rt_cb", CONFIG_AIC_REALTIME_CB_STACK, h, 4, &h->cb_task,
                            MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) != pdPASS) {
        RT_MEM_ERROR("callback task creation failed");
        h->cb_alive = 0;
        xEventGroupSetBits(h->events, EV_CB_DONE);
    }
    return ESP_OK;
}

esp_err_t aic_realtime_stop(aic_realtime_handle_t h) {
    if (!h) return ESP_ERR_INVALID_ARG;
    xEventGroupSetBits(h->events, EV_STOP);
    return ESP_OK;
}

esp_err_t aic_realtime_destroy(aic_realtime_handle_t h) {
    if (!h) return ESP_OK;
    if (h->events) xEventGroupSetBits(h->events, EV_STOP);
    for (int i = 0; i < 80; i++) {
        if ((!h->started || h->mgr_exited) && (h->cb_alive == 0)) break;
        vTaskDelay(pdMS_TO_TICKS(100));
    }
    if ((h->started && !h->mgr_exited) || h->cb_alive != 0) return ESP_ERR_TIMEOUT;

    // 两个任务都在退出后挂起，由这里跨任务删除，PSRAM 栈不走自删。
    if (h->mgr_task) vTaskDelete(h->mgr_task);
    if (h->cb_task) vTaskDelete(h->cb_task);

    free(h->server_url); free(h->credential); free(h->model);
    free(h->voice); free(h->prompt); free(h->cert_pem);
    free(h->http_origin); free(h->ws_origin); free(h->create_url);
    free(h->ws_auth_hdr); free(h->bearer);
    free(h->rx_asm); free(h->pcm_scratch); free(h->ws_arena_mem); free(h->tx_json);

    if (h->events) vEventGroupDelete(h->events);
    if (h->tx_mutex) vSemaphoreDelete(h->tx_mutex);
    if (h->up_sem) vSemaphoreDelete(h->up_sem);
    if (h->q_up_free) vQueueDelete(h->q_up_free);
    if (h->q_up_ready) vQueueDelete(h->q_up_ready);
    if (h->q_dn_free) vQueueDelete(h->q_dn_free);
    if (h->q_dn_ready) vQueueDelete(h->q_dn_ready);
    if (h->q_cb) vQueueDelete(h->q_cb);
    free(h->q_cb_storage);
    free(h->q_cb_struct);
    free(h->rtos_mem);
    free(h);
    return ESP_OK;
}

aic_rt_state_t aic_realtime_state(aic_realtime_handle_t h) { return h ? h->state : AIC_RT_STATE_STOPPED; }
const char *aic_realtime_session_id(aic_realtime_handle_t h) { return h ? h->session_id : ""; }
int aic_realtime_input_sample_rate(aic_realtime_handle_t h) { return h ? h->in_rate : 16000; }
int aic_realtime_output_sample_rate(aic_realtime_handle_t h) { return h ? h->out_rate : 24000; }
