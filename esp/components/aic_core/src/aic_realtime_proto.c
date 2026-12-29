#include "aic_realtime_proto.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "aic_base64.h"

static int is_nonempty(const char *s) { return s && s[0] != '\0'; }

int aic_rt_build_create_body(aic_jw_t *w, const char *model,
                             const char *agent_id, const char *voice, const char *prompt) {
    if (!w || !is_nonempty(model)) return 0;
    aic_jw_reset(w);
    aic_jw_ch(w, '{');
    int f = 1;
    aic_jw_kv_str(w, &f, "model", model, strlen(model));
    if (is_nonempty(agent_id)) aic_jw_kv_str(w, &f, "agent_id", agent_id, strlen(agent_id));
    if (is_nonempty(voice)) aic_jw_kv_str(w, &f, "voice", voice, strlen(voice));
    if (is_nonempty(prompt)) aic_jw_kv_str(w, &f, "prompt", prompt, strlen(prompt));
    aic_jw_field_prefix(w, &f, "auto_tts");
    aic_jw_raw(w, "true", 4);
    aic_jw_ch(w, '}');
    return !w->failed;
}

int aic_rt_extract_session_id(const char *body, size_t len, void *arena_buf, size_t arena_cap,
                              char *out_id, size_t out_cap) {
    if (!body || !arena_buf || !out_id || out_cap < 2) return 0;
    aic_arena_t ar;
    aic_arena_init(&ar, arena_buf, arena_cap);
    aic_json_node_t *root = NULL;
    char err[64];
    if (!aic_json_parse(body, len, &ar, &root, err, sizeof(err)) || root->type != AIC_JSON_OBJ) return 0;
    const char *id = NULL;
    size_t id_len = 0;
    if (!aic_json_get_str(aic_json_obj_get(root, "id"), &id, &id_len) || id_len == 0 || id_len >= out_cap) {
        /* tolerate {"data":{"id":...}} wrapper if platform middleware wraps */
        const aic_json_node_t *data = aic_json_obj_get(root, "data");
        if (data && aic_json_get_str(aic_json_obj_get(data, "id"), &id, &id_len) && id_len > 0 && id_len < out_cap) {
            memcpy(out_id, id, id_len);
            out_id[id_len] = '\0';
            return 1;
        }
        return 0;
    }
    memcpy(out_id, id, id_len);
    out_id[id_len] = '\0';
    return 1;
}

int aic_rt_build_audio_append(aic_jw_t *w, const int16_t *pcm, size_t samples, int sample_rate) {
    if (!w || (!pcm && samples) || samples == 0 || sample_rate <= 0) return 0;
    size_t raw_len = samples * 2;
    size_t b64_cap = 4 * ((raw_len + 2) / 3) + 8;
    char *b64 = (char *)malloc(b64_cap);
    if (!b64) return 0;
    size_t bn = aic_b64_encode((const uint8_t *)pcm, raw_len, b64, b64_cap, 0, 1);
    if (!bn) { free(b64); return 0; }
    aic_jw_reset(w);
    aic_jw_ch(w, '{');
    int f = 1;
    aic_jw_kv_str(w, &f, "type", "audio.append", 12);
    aic_jw_field_prefix(w, &f, "sample_rate");
    aic_jw_int64(w, sample_rate);
    aic_jw_kv_str(w, &f, "audio", b64, bn);
    aic_jw_ch(w, '}');
    free(b64);
    return !w->failed;
}

int aic_rt_build_interrupt(aic_jw_t *w, const char *turn_id, int audio_end_ms) {
    if (!w) return 0;
    aic_jw_reset(w);
    aic_jw_ch(w, '{');
    int f = 1;
    aic_jw_kv_str(w, &f, "type", "interrupt", 9);
    if (is_nonempty(turn_id)) aic_jw_kv_str(w, &f, "turn_id", turn_id, strlen(turn_id));
    if (audio_end_ms >= 0) {
        aic_jw_field_prefix(w, &f, "audio_end_ms");
        aic_jw_int64(w, audio_end_ms);
    }
    aic_jw_ch(w, '}');
    return !w->failed;
}

int aic_rt_build_text_submit(aic_jw_t *w, const char *text, const char *input_id) {
    if (!w || !is_nonempty(text)) return 0;
    aic_jw_reset(w);
    aic_jw_ch(w, '{');
    int f = 1;
    aic_jw_kv_str(w, &f, "type", "session.submit", 14);
    if (is_nonempty(input_id)) aic_jw_kv_str(w, &f, "input_id", input_id, strlen(input_id));
    aic_jw_field_prefix(w, &f, "input");
    aic_jw_ch(w, '[');
    aic_jw_ch(w, '{');
    int ifirst = 1;
    aic_jw_kv_str(w, &ifirst, "type", "text", 4);
    aic_jw_kv_str(w, &ifirst, "from", "realtime_text", 13);
    aic_jw_kv_str(w, &ifirst, "text", text, strlen(text));
    aic_jw_ch(w, '}');
    aic_jw_ch(w, ']');
    aic_jw_ch(w, '}');
    return !w->failed;
}

int aic_rt_build_ping(aic_jw_t *w) {
    if (!w) return 0;
    aic_jw_reset(w);
    aic_jw_raw(w, "{\"type\":\"ping\"}", sizeof("{\"type\":\"ping\"}") - 1);
    return !w->failed;
}

static const char *str_opt(const aic_json_node_t *obj, const char *key, size_t *len) {
    const char *s = NULL;
    size_t n = 0;
    if (!aic_json_get_str(aic_json_obj_get(obj, key), &s, &n)) return NULL;
    if (len) *len = n;
    return s;
}

static int int_opt(const aic_json_node_t *obj, const char *key, int def_val) {
    int64_t v = 0;
    if (!aic_json_get_int64(aic_json_obj_get(obj, key), &v)) return def_val;
    if (v > 100000000 || v < -100000000) return def_val;
    return (int)v;
}

int aic_rt_parse_event(const char *json, size_t len, aic_arena_t *arena, aic_rt_event_t *ev) {
    if (!json || !arena || !ev) return 0;
    memset(ev, 0, sizeof(*ev));
    ev->audio_end_ms = -1;
    aic_json_node_t *root = NULL;
    char err[64];
    if (!aic_json_parse(json, len, arena, &root, err, sizeof(err)) || root->type != AIC_JSON_OBJ) return 0;
    const char *type = str_opt(root, "type", NULL);
    if (!type) return 0;

    if (strcmp(type, "session.ready") == 0) {
        ev->type = AIC_RT_EV_READY;
        ev->driver = str_opt(root, "driver", NULL);
        const aic_json_node_t *ai = aic_json_obj_get(root, "audio_input");
        const aic_json_node_t *ao = aic_json_obj_get(root, "audio_output");
        ev->sample_rate = ai ? int_opt(ai, "sample_rate", 0) : 0;
        ev->out_sample_rate = ao ? int_opt(ao, "sample_rate", 0) : 0;
        return 1;
    }
    if (strcmp(type, "session.synced") == 0) { ev->type = AIC_RT_EV_SYNCED; return 1; }
    if (strcmp(type, "session.accepted") == 0) { ev->type = AIC_RT_EV_SESSION_ACCEPTED; return 1; }
    if (strcmp(type, "assistant.started") == 0) { ev->type = AIC_RT_EV_ASSISTANT_STARTED; ev->turn_id = str_opt(root, "turn_id", NULL); ev->item_id = str_opt(root, "item_id", NULL); return 1; }
    if (strcmp(type, "assistant.audio") == 0) {
        ev->type = AIC_RT_EV_AUDIO;
        ev->audio = str_opt(root, "audio", &ev->audio_b64_len);
        ev->sample_rate = int_opt(root, "sample_rate", 0);
        ev->turn_id = str_opt(root, "turn_id", NULL);
        ev->item_id = str_opt(root, "item_id", NULL);
        if (ev->audio == NULL) { ev->type = AIC_RT_EV_UNKNOWN; } /* url-based chat audio not handled here */
        return 1;
    }
    if (strcmp(type, "assistant.done") == 0) { ev->type = AIC_RT_EV_ASSISTANT_DONE; ev->turn_id = str_opt(root, "turn_id", NULL); ev->item_id = str_opt(root, "item_id", NULL); ev->status = str_opt(root, "status", NULL); return 1; }
    if (strcmp(type, "assistant.transcript.delta") == 0 || strcmp(type, "assistant.text.delta") == 0) {
        ev->type = AIC_RT_EV_TRANSCRIPT_DELTA; ev->turn_id = str_opt(root, "turn_id", NULL); ev->delta = str_opt(root, "delta", NULL); return 1;
    }
    if (strcmp(type, "user.speech.started") == 0) { ev->type = AIC_RT_EV_SPEECH_STARTED; ev->turn_id = str_opt(root, "turn_id", NULL); return 1; }
    if (strcmp(type, "user.speech.stopped") == 0) { ev->type = AIC_RT_EV_SPEECH_STOPPED; ev->turn_id = str_opt(root, "turn_id", NULL); return 1; }
    if (strcmp(type, "user.transcript.final") == 0) { ev->type = AIC_RT_EV_USER_TRANSCRIPT_FINAL; ev->delta = str_opt(root, "delta", NULL); ev->turn_id = str_opt(root, "turn_id", NULL); return 1; }
    if (strcmp(type, "user.transcript.delta") == 0) { ev->type = AIC_RT_EV_USER_TRANSCRIPT_DELTA; ev->delta = str_opt(root, "delta", NULL); return 1; }
    if (strcmp(type, "turn.interrupted") == 0) { ev->type = AIC_RT_EV_TURN_INTERRUPTED; ev->turn_id = str_opt(root, "turn_id", NULL); return 1; }
    if (strcmp(type, "error") == 0) {
        ev->type = AIC_RT_EV_ERROR; ev->error = str_opt(root, "error", NULL); ev->scope = str_opt(root, "scope", NULL); return 1;
    }
    if (strcmp(type, "pong") == 0) { ev->type = AIC_RT_EV_PONG; return 1; }
    if (strcmp(type, "tool.state") == 0) { ev->type = AIC_RT_EV_TOOL_STATE; return 1; }
    if (strcmp(type, "task.updated") == 0) { ev->type = AIC_RT_EV_TASK_UPDATED; return 1; }
    ev->type = AIC_RT_EV_UNKNOWN;
    return 1;
}
