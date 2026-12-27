#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#include "esp_err.h"
#include "aic_realtime_proto.h"

#ifdef __cplusplus
extern "C" {
#endif

typedef struct aic_realtime *aic_realtime_handle_t;

typedef enum {
    AIC_RT_STATE_STOPPED = 0,
    AIC_RT_STATE_CREATING_SESSION,
    AIC_RT_STATE_CONNECTING,
    AIC_RT_STATE_ONLINE,
    AIC_RT_STATE_RECONNECTING,
} aic_rt_state_t;

/* Delivered on a dedicated callback task (NOT on WS receive task). */
typedef struct {
    aic_rt_event_type_t type;
    int sample_rate;
    int out_sample_rate;
    char session_id[64];
    char turn_id[64];
    char text[256];              /* transcript delta/final, or error text */
    char status[32];
} aic_rt_cb_event_t;

typedef struct {
    const char *server_url;      /* copied by init */
    const char *credential;      /* composite device credential; copied by init */
    const char *model;           /* kind=realtime logical model custom_id (copied); e.g. "qwen3.8-omni-flash-realtime" */
    const char *agent_id;        /* optional (copied, may be NULL) */
    const char *voice;           /* optional e.g. "Tina" (copied, may be NULL) */
    const char *prompt;          /* optional appended prompt (copied, may be NULL) */
    const char *session_id;      /* optional existing session id to resume (copied, may be NULL) */
    const char *cert_pem;        /* optional custom CA PEM (pointer kept; NULL = cert bundle) */
    int echo_guard_ms;           /* drop mic uplink while within this many ms of last audio output (default 400; 0 disables half-duplex guard) */
    void (*on_state)(aic_rt_state_t state, const char *detail, void *user);
    void (*on_event)(const aic_rt_cb_event_t *ev, void *user);
    void *user;
} aic_realtime_config_t;

esp_err_t aic_realtime_init(const aic_realtime_config_t *cfg, aic_realtime_handle_t *out);
esp_err_t aic_realtime_start(aic_realtime_handle_t h);
esp_err_t aic_realtime_stop(aic_realtime_handle_t h);
esp_err_t aic_realtime_destroy(aic_realtime_handle_t h);

/* Mic task pushes mono PCM16 samples at input sample rate (from on_event READY sample_rate, default 16000).
 * Drops (returns false) when muted/echo-guarded or queue full. Non-blocking. */
bool aic_realtime_push_mic_pcm(aic_realtime_handle_t h, const int16_t *pcm, size_t samples);

/* Speaker task pulls decoded PCM samples (rate returned in *out_sample_rate). Blocks up to timeout_ms.
 * Returns sample count written to out_buf (0 on timeout). */
size_t aic_realtime_read_audio_pcm(aic_realtime_handle_t h, int16_t *out_buf, size_t max_samples,
                                   int *out_sample_rate, uint32_t timeout_ms);

/* Interrupt current response, clear pending local audio buffer, and notify server. */
esp_err_t aic_realtime_interrupt(aic_realtime_handle_t h);

/* Send text input (session.submit) into native session (upstream model answers via voice). */
esp_err_t aic_realtime_send_text(aic_realtime_handle_t h, const char *text);

/* Clear pending playback PCM queue (used by app on manual barge-in). */
void aic_realtime_flush_audio(aic_realtime_handle_t h);

void aic_realtime_set_mic_muted(aic_realtime_handle_t h, bool muted);
bool aic_realtime_is_mic_muted(aic_realtime_handle_t h);

/* Switch to a different agent: updates agent_id (copied), drops local audio queues and session id,
 * and reconnects WS by creating a fresh server session for the new agent. */
void aic_realtime_set_agent(aic_realtime_handle_t h, const char *agent_id);

/* Conversation mode gate (default OFF at boot: no session/WS until enabled).
 * Disable closes WS, clears local audio and deletes server session before returning to standby. */
void aic_realtime_set_conversation_enabled(aic_realtime_handle_t h, bool enabled);
bool aic_realtime_is_conversation_enabled(aic_realtime_handle_t h);

aic_rt_state_t aic_realtime_state(aic_realtime_handle_t h);
const char *aic_realtime_session_id(aic_realtime_handle_t h);
int aic_realtime_input_sample_rate(aic_realtime_handle_t h);
int aic_realtime_output_sample_rate(aic_realtime_handle_t h);

#ifdef __cplusplus
}
#endif
