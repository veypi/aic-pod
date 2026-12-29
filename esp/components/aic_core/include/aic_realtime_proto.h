#pragma once

#include <stddef.h>
#include <stdint.h>

#include "aic_json.h"

#ifdef __cplusplus
extern "C" {
#endif

/* Pure-C JSON builders/parsers for AIC persistent Realtime Session WS (/api/ai/sessions/{id}/realtime).
 * Client sends single `model` field on create (server derives chat vs native driver from model kind). */

int aic_rt_build_create_body(aic_jw_t *w, const char *model,
                             const char *agent_id, const char *voice, const char *prompt);

int aic_rt_extract_session_id(const char *body, size_t len, void *arena_buf, size_t arena_cap,
                              char *out_id, size_t out_cap);

/* audio.append with standard base64 (with '=' padding) of little-endian PCM16 bytes. */
int aic_rt_build_audio_append(aic_jw_t *w, const int16_t *pcm, size_t samples, int sample_rate);

int aic_rt_build_interrupt(aic_jw_t *w, const char *turn_id, int audio_end_ms);
int aic_rt_build_text_submit(aic_jw_t *w, const char *text, const char *input_id);
int aic_rt_build_ping(aic_jw_t *w);

typedef enum {
    AIC_RT_EV_UNKNOWN = 0,
    AIC_RT_EV_READY,
    AIC_RT_EV_SYNCED,
    AIC_RT_EV_SESSION_ACCEPTED,
    AIC_RT_EV_ASSISTANT_STARTED,
    AIC_RT_EV_AUDIO,
    AIC_RT_EV_ASSISTANT_DONE,
    AIC_RT_EV_TRANSCRIPT_DELTA,
    AIC_RT_EV_SPEECH_STARTED,
    AIC_RT_EV_SPEECH_STOPPED,
    AIC_RT_EV_USER_TRANSCRIPT_FINAL,
    AIC_RT_EV_USER_TRANSCRIPT_DELTA,
    AIC_RT_EV_TURN_INTERRUPTED,
    AIC_RT_EV_ERROR,
    AIC_RT_EV_PONG,
    AIC_RT_EV_TOOL_STATE,
    AIC_RT_EV_TASK_UPDATED,
} aic_rt_event_type_t;

typedef struct {
    aic_rt_event_type_t type;
    const char *driver;          /* READY */
    int sample_rate;             /* AUDIO sample_rate, or READY audio_input.sample_rate */
    int out_sample_rate;         /* READY audio_output.sample_rate */
    int audio_end_ms;            /* -1 if absent */
    const char *turn_id;
    const char *item_id;
    const char *delta;           /* transcript delta / user.transcript.final text (key: delta) */
    const char *status;
    const char *error;
    const char *scope;
    const char *audio;           /* base64 payload for AUDIO */
    size_t audio_b64_len;
} aic_rt_event_t;

/* Parse one complete WS text JSON message into ev (string pointers refer into caller's arena). */
int aic_rt_parse_event(const char *json, size_t len, aic_arena_t *arena, aic_rt_event_t *ev);

#ifdef __cplusplus
}
#endif
