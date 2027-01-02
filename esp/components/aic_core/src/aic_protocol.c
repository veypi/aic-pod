#include "aic_protocol.h"

#include <stdio.h>
#include <string.h>

#include "aic_base64.h"
#include "aic_sha256.h"

static int ver_syntax_ok(const char *v) {
    if (!v || !*v || *v == '.' || v[strlen(v) - 1] == '.' || strstr(v, "..")) return 0;
    for (const char *p = v; *p; p++) {
        if (*p != '.' && (*p < '0' || *p > '9')) return 0;
    }
    return 1;
}

static int label_num_part(const char *label, const char **num_out) {
    static const char prefix[] = "aic/";
    if (!label || strncmp(label, prefix, 4) != 0) return 0;
    const char *num = label + 4;
    if (!ver_syntax_ok(num)) return 0;
    if (num_out) *num_out = num;
    return 1;
}

static unsigned long long next_ver_seg(const char **p) {
    unsigned long long n = 0;
    while (**p >= '0' && **p <= '9') {
        unsigned d = (unsigned)(**p - '0');
        if (n > 922337203685477580ULL) return 922337203685477580ULL;
        n = n * 10 + d;
        (*p)++;
    }
    return n;
}

int aic_protocol_version_label_valid(const char *label) {
    const char *num = NULL;
    return label_num_part(label, &num);
}

int aic_protocol_version_at_least(const char *client_ver, const char *min_ver) {
    const char *cp = NULL, *mp = NULL;
    if (!label_num_part(client_ver, &cp) || !label_num_part(min_ver, &mp)) return 0;
    for (;;) {
        unsigned long long c = next_ver_seg(&cp);
        unsigned long long m = next_ver_seg(&mp);
        if (c < m) return 0;
        if (c > m) return 1;
        int ce = (*cp == '\0'), me = (*mp == '\0');
        if (ce && me) return 1;
        if (!ce) { if (*cp != '.') return 0; cp++; }
        if (!me) { if (*mp != '.') return 0; mp++; }
    }
}

void aic_nonce_cache_init(aic_nonce_cache_t *c) {
    memset(c, 0, sizeof(*c));
}

int aic_nonce_check_and_mark(aic_nonce_cache_t *c, const char *nonce,
                             int64_t nonce_deadline_ms, int64_t now_ms) {
    if (!c || !nonce || !nonce[0]) return 0;
    /* Evict expired in place */
    size_t n = strlen(nonce);
    if (n == 0 || n > 128) return 0;
    for (int i = 0; i < AIC_NONCE_CACHE_CAP; i++) {
        if (c->nonce[i][0] && c->deadline_ms[i] <= now_ms) c->nonce[i][0] = '\0';
    }
    for (int i = 0; i < AIC_NONCE_CACHE_CAP; i++) {
        if (c->nonce[i][0] && strcmp(c->nonce[i], nonce) == 0) return 0;
    }
    int slot = -1;
    for (int i = 0; i < AIC_NONCE_CACHE_CAP; i++) {
        if (!c->nonce[i][0]) { slot = i; break; }
    }
    if (slot < 0) {
        slot = c->next_idx;
        c->next_idx = (c->next_idx + 1) % AIC_NONCE_CACHE_CAP;
    }
    memcpy(c->nonce[slot], nonce, n + 1);
    c->deadline_ms[slot] = nonce_deadline_ms;
    return 1;
}

int aic_valid_req_id(const char *s, size_t n) {
    if (!s || n < 1 || n > 128) return 0;
    for (size_t i = 0; i < n; i++) {
        char c = s[i];
        if (!((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') ||
              (c >= '0' && c <= '9') || c == '_' || c == ':' || c == '-')) return 0;
    }
    return 1;
}

int aic_valid_cmd_name(const char *s, size_t n) {
    if (!s || n < 1 || n > 64) return 0;
    if (!(s[0] >= 'a' && s[0] <= 'z')) return 0;
    for (size_t i = 1; i < n; i++) {
        char c = s[i];
        if (!((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
              (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-')) return 0;
    }
    return 1;
}

int aic_derive_ktool_b64(const char *secret, size_t secret_len,
                         const char *host_id, char out_b64[44]) {
    if (!secret || !secret_len || !host_id || !host_id[0] || !out_b64) return 0;
    static const char info[] = "aic/host/tool-request/v1";
    uint8_t raw[32];
    if (!aic_hkdf_sha256((const uint8_t *)secret, secret_len,
                         (const uint8_t *)host_id, strlen(host_id),
                         (const uint8_t *)info, sizeof(info) - 1, raw, 32)) return 0;
    size_t n = aic_b64_encode(raw, 32, out_b64, 44, 1, 0);
    memset(raw, 0, sizeof(raw));
    return n == 43;
}

int aic_build_exec_response(const char *request_id, const char *content, size_t content_len,
                            int exit_code, int truncated, aic_jw_t *out) {
    if (!out || !request_id || (!content && content_len)) return 0;
    aic_jw_reset(out);
    aic_jw_ch(out, '{');
    int first = 1;
    aic_jw_kv_str(out, &first, "protocol", AIC_PROTOCOL_NAME, strlen(AIC_PROTOCOL_NAME));
    aic_jw_kv_str(out, &first, "request_id", request_id, strlen(request_id));
    aic_jw_field_prefix(out, &first, "result");
    aic_jw_ch(out, '{');
    int rfirst = 1;
    aic_jw_kv_str(out, &rfirst, "content", content ? content : "", content ? content_len : 0);
    aic_jw_field_prefix(out, &rfirst, "attrs");
    aic_jw_ch(out, '{');
    char ec[16];
    int en = snprintf(ec, sizeof(ec), "%d", exit_code);
    int afirst = 1;
    aic_jw_field_prefix(out, &afirst, "exit_code");
    aic_jw_str_go(out, ec, en > 0 ? (size_t)en : 0);
    if (truncated) {
        aic_jw_kv_str(out, &afirst, "truncated", "true", 4);
    }
    aic_jw_ch(out, '}'); /* attrs */
    aic_jw_ch(out, '}'); /* result */
    aic_jw_ch(out, '}'); /* root */
    return !out->failed;
}

int aic_build_fault_response(const char *request_id, const char *code, const char *message, aic_jw_t *out) {
    if (!out || !request_id || !code || !message) return 0;
    aic_jw_reset(out);
    aic_jw_ch(out, '{');
    int first = 1;
    aic_jw_kv_str(out, &first, "protocol", AIC_PROTOCOL_NAME, strlen(AIC_PROTOCOL_NAME));
    aic_jw_kv_str(out, &first, "request_id", request_id, strlen(request_id));
    aic_jw_field_prefix(out, &first, "error");
    aic_jw_ch(out, '{');
    int efirst = 1;
    aic_jw_kv_str(out, &efirst, "code", code, strlen(code));
    aic_jw_kv_str(out, &efirst, "message", message, strlen(message));
    aic_jw_ch(out, '}');
    aic_jw_ch(out, '}');
    return !out->failed;
}

int aic_build_cancel_response(const char *request_id, aic_jw_t *out) {
    if (!out || !request_id) return 0;
    aic_jw_reset(out);
    aic_jw_ch(out, '{');
    int f = 1;
    aic_jw_kv_str(out, &f, "protocol", AIC_PROTOCOL_NAME, strlen(AIC_PROTOCOL_NAME));
    aic_jw_kv_str(out, &f, "request_id", request_id, strlen(request_id));
    aic_jw_field_prefix(out, &f, "result");
    aic_jw_raw(out, "{\"cancel_requested\":true}", sizeof("{\"cancel_requested\":true}") - 1);
    aic_jw_ch(out, '}');
    return !out->failed;
}

void aic_nats_sign_preimage(const char *ktool_b64, const uint8_t *preimage, size_t len, char out_sig[44]) {
    uint8_t mac[32];
    aic_hmac_sha256_2((const uint8_t *)ktool_b64, strlen(ktool_b64),
                      (const uint8_t *)AIC_PROTOCOL_HMAC_PREFIX, AIC_PROTOCOL_HMAC_PREFIX_LEN,
                      preimage, len, mac);
    size_t n = aic_b64_encode(mac, 32, out_sig, 44, 1, 0);
    (void)n;
}

/* ---- helpers ---- */

static void set_err(char *buf, size_t cap, const char *msg) {
    if (!buf || cap == 0) return;
    size_t n = strlen(msg);
    if (n >= cap) n = cap - 1;
    memcpy(buf, msg, n);
    buf[n] = '\0';
}

static int keys_allowed(const aic_json_node_t *obj, const char *const *allowed, size_t count,
                        char *err, size_t err_cap) {
    for (const aic_json_node_t *c = obj->first_child; c; c = c->next) {
        int ok = 0;
        for (size_t i = 0; i < count; i++) {
            if (strlen(allowed[i]) == c->key_len && memcmp(c->key, allowed[i], c->key_len) == 0) { ok = 1; break; }
        }
        if (!ok) {
            if (err && err_cap) snprintf(err, err_cap, "unknown field '%.*s'", (int)c->key_len, c->key);
            return 0;
        }
    }
    return 1;
}

/* Go struct string field (no omitempty): always emit even if empty. */
static int emit_str_field(const aic_json_node_t *obj, const char *key, aic_jw_t *w, int *first, int required_present) {
    const aic_json_node_t *n = aic_json_obj_get(obj, key);
    if (!n) {
        if (required_present) return 0; /* missing required Go string? Go unmarshal leaves "" if absent! */
        aic_jw_kv_str(w, first, key, "", 0);
        return !w->failed;
    }
    const char *s; size_t len;
    if (!aic_json_get_str(n, &s, &len)) return 0;
    aic_jw_kv_str(w, first, key, s, len);
    return !w->failed;
}

/* Go string field with omitempty: omit when absent or empty string. */
static int emit_str_omitempty(const aic_json_node_t *obj, const char *key, aic_jw_t *w, int *first) {
    const aic_json_node_t *n = aic_json_obj_get(obj, key);
    if (!n) return 1;
    const char *s; size_t len;
    if (!aic_json_get_str(n, &s, &len)) return 0;
    if (len == 0) return 1;
    aic_jw_kv_str(w, first, key, s, len);
    return !w->failed;
}

static int emit_int_field(const aic_json_node_t *obj, const char *key, aic_jw_t *w, int *first, int omit_if_zero) {
    const aic_json_node_t *n = aic_json_obj_get(obj, key);
    if (!n) {
        if (omit_if_zero) return 1;
        aic_jw_field_prefix(w, first, key);
        aic_jw_int64(w, 0);
        return !w->failed;
    }
    int64_t v;
    if (!aic_json_get_int64(n, &v)) return 0;
    if (omit_if_zero && v == 0) return 1;
    aic_jw_field_prefix(w, first, key);
    aic_jw_int64(w, v);
    return !w->failed;
}

static int emit_exec_obj(const aic_json_node_t *ex, aic_jw_t *w) {
    static const char *const allowed[] = {"script", "workdir", "stdin", "nosandbox", "wait_ms"};
    if (!ex || ex->type != AIC_JSON_OBJ) return 0;
    if (!keys_allowed(ex, allowed, sizeof(allowed) / sizeof(allowed[0]), NULL, 0)) return 0;
    aic_jw_ch(w, '{');
    int first = 1;
    if (!emit_str_field(ex, "script", w, &first, 0)) return 0;
    if (!emit_str_omitempty(ex, "workdir", w, &first)) return 0;
    if (!emit_str_omitempty(ex, "stdin", w, &first)) return 0;
    const aic_json_node_t *ns = aic_json_obj_get(ex, "nosandbox");
    if (ns) {
        int b;
        if (!aic_json_get_bool(ns, &b)) return 0;
        if (b) { aic_jw_field_prefix(w, &first, "nosandbox"); aic_jw_raw(w, "true", 4); }
    }
    if (!emit_int_field(ex, "wait_ms", w, &first, 1)) return 0;
    aic_jw_ch(w, '}');
    return !w->failed;
}

static int emit_fs_obj(const aic_json_node_t *fs, aic_jw_t *w) {
    static const char *const allowed[] = {"method", "action", "args"};
    if (!fs || fs->type != AIC_JSON_OBJ) return 0;
    if (!keys_allowed(fs, allowed, sizeof(allowed) / sizeof(allowed[0]), NULL, 0)) return 0;
    aic_jw_ch(w, '{');
    int first = 1;
    if (!emit_str_field(fs, "method", w, &first, 0)) return 0;
    if (!emit_str_omitempty(fs, "action", w, &first)) return 0;
    aic_jw_field_prefix(w, &first, "args");
    const aic_json_node_t *args = aic_json_obj_get(fs, "args");
    if (args) aic_jw_node_compact_go(w, args);
    else aic_jw_raw(w, "null", 4);
    aic_jw_ch(w, '}');
    return !w->failed;
}

static int emit_request_obj(const aic_json_node_t *req, aic_jw_t *w) {
    static const char *const allowed[] = {"protocol", "request_id", "action", "exec", "fs", "cancel_id", "timeout_ms"};
    if (!req || req->type != AIC_JSON_OBJ) return 0;
    if (!keys_allowed(req, allowed, sizeof(allowed) / sizeof(allowed[0]), NULL, 0)) return 0;
    aic_jw_ch(w, '{');
    int first = 1;
    if (!emit_str_field(req, "protocol", w, &first, 0)) return 0;
    if (!emit_str_field(req, "request_id", w, &first, 0)) return 0;
    if (!emit_str_field(req, "action", w, &first, 0)) return 0;
    const aic_json_node_t *ex = aic_json_obj_get(req, "exec");
    if (ex && ex->type != AIC_JSON_NULL) {
        aic_jw_field_prefix(w, &first, "exec");
        if (!emit_exec_obj(ex, w)) return 0;
    }
    const aic_json_node_t *fs = aic_json_obj_get(req, "fs");
    if (fs && fs->type != AIC_JSON_NULL) {
        aic_jw_field_prefix(w, &first, "fs");
        if (!emit_fs_obj(fs, w)) return 0;
    }
    if (!emit_str_omitempty(req, "cancel_id", w, &first)) return 0;
    if (!emit_int_field(req, "timeout_ms", w, &first, 1)) return 0;
    aic_jw_ch(w, '}');
    return !w->failed;
}

int aic_nats_preimage_from_root(const aic_json_node_t *root, aic_jw_t *out,
                                char *err, size_t err_cap) {
    static const char *const allowed[] = {
        "host_id", "relay_host_id", "subject", "caller", "origin", "agent_id", "scope", "authorization_until_ms",
        "grant_approved", "nonce", "deadline_ms", "request", "signature",
    };
    if (!root || root->type != AIC_JSON_OBJ) { set_err(err, err_cap, "envelope must be JSON object"); return 0; }
    if (!keys_allowed(root, allowed, sizeof(allowed) / sizeof(allowed[0]), err, err_cap)) return 0;
    aic_jw_reset(out);
    aic_jw_ch(out, '{');
    int first = 1;
    int ok = emit_str_field(root, "host_id", out, &first, 0) &&
             emit_str_omitempty(root, "relay_host_id", out, &first) &&
             emit_str_field(root, "subject", out, &first, 0) &&
             emit_str_field(root, "caller", out, &first, 0) &&
             emit_str_omitempty(root, "origin", out, &first) &&
             emit_str_omitempty(root, "agent_id", out, &first) &&
             emit_str_omitempty(root, "scope", out, &first) &&
             emit_int_field(root, "authorization_until_ms", out, &first, 0);
    if (ok) {
        const aic_json_node_t *ga = aic_json_obj_get(root, "grant_approved");
        if (ga) {
            int b;
            if (!aic_json_get_bool(ga, &b)) ok = 0;
            else if (b) { aic_jw_field_prefix(out, &first, "grant_approved"); aic_jw_raw(out, "true", 4); }
        }
    }
    ok = ok && emit_str_field(root, "nonce", out, &first, 0) &&
               emit_int_field(root, "deadline_ms", out, &first, 0);
    if (ok) {
        const aic_json_node_t *req = aic_json_obj_get(root, "request");
        aic_jw_field_prefix(out, &first, "request");
        if (!req || !emit_request_obj(req, out)) ok = 0;
    }
    if (ok) {
        /* signature is always "" in preimage */
        aic_jw_field_prefix(out, &first, "signature");
        aic_jw_raw(out, "\"\"", 2);
    }
    aic_jw_ch(out, '}');
    if (!ok || out->failed) {
        set_err(err, err_cap, "invalid envelope field type or preimage too large");
        return 0;
    }
    return 1;
}

/* Extract compact FS args into arena string for convenience? Not needed: out stores node ptr. */

static int str_eq(const char *s, size_t n, const char *lit) {
    size_t ln = strlen(lit);
    return s && n == ln && memcmp(s, lit, ln) == 0;
}

static int validate_request_node(const aic_json_node_t *req, const char **fault_code, char *err, size_t err_cap) {
    const char *protocol_s = NULL, *action = NULL, *id = NULL;
    size_t protocol_n = 0, action_n = 0, id_n = 0;
    if (!aic_json_get_str(aic_json_obj_get(req, "protocol"), &protocol_s, &protocol_n) ||
        !aic_json_get_str(aic_json_obj_get(req, "request_id"), &id, &id_n) ||
        !aic_json_get_str(aic_json_obj_get(req, "action"), &action, &action_n)) {
        *fault_code = "invalid_argument"; set_err(err, err_cap, "request missing string fields"); return 0;
    }
    int64_t timeout_ms = 0;
    const aic_json_node_t *tnode = aic_json_obj_get(req, "timeout_ms");
    if (tnode) {
        if (!aic_json_get_int64(tnode, &timeout_ms)) { *fault_code = "invalid_argument"; set_err(err, err_cap, "timeout_ms must be int"); return 0; }
    }
    if (!aic_valid_req_id(id, id_n) || timeout_ms < 0 || timeout_ms > 1800000) {
        *fault_code = "invalid_argument"; set_err(err, err_cap, "invalid request identity or timeout"); return 0;
    }
    const aic_json_node_t *ex = aic_json_obj_get(req, "exec");
    const aic_json_node_t *fs = aic_json_obj_get(req, "fs");
    const aic_json_node_t *cid = aic_json_obj_get(req, "cancel_id");
    int has_ex = ex && ex->type != AIC_JSON_NULL;
    int has_fs = fs && fs->type != AIC_JSON_NULL;
    int has_cid = 0;
    if (cid) {
        const char *cs; size_t cn;
        if (!aic_json_get_str(cid, &cs, &cn)) { *fault_code = "invalid_argument"; set_err(err, err_cap, "cancel_id must be string"); return 0; }
        has_cid = (cn > 0);
    }
    if (has_ex && !(action_n == 4 && memcmp(action, "exec", 4) == 0)) { *fault_code = "invalid_argument"; set_err(err, err_cap, "exec payload requires action=exec"); return 0; }
    if (has_fs && !(action_n == 2 && memcmp(action, "fs", 2) == 0)) { *fault_code = "invalid_argument"; set_err(err, err_cap, "fs payload requires action=fs"); return 0; }
    if (has_cid && !(action_n == 6 && memcmp(action, "cancel", 6) == 0)) { *fault_code = "invalid_argument"; set_err(err, err_cap, "cancel_id requires action=cancel"); return 0; }

    if (action_n == 4 && memcmp(action, "exec", 4) == 0) {
        if (!has_ex) { *fault_code = "invalid_argument"; set_err(err, err_cap, "exec action requires exec payload"); return 0; }
        /* Unknown keys already checked during preimage build; verify explicitly here too */
        static const char *const ex_allowed[] = {"script", "workdir", "stdin", "nosandbox", "wait_ms"};
        if (!keys_allowed(ex, ex_allowed, 5, err, err_cap)) { *fault_code = "invalid_argument"; return 0; }
        const char *script; size_t sn;
        if (!aic_json_get_str(aic_json_obj_get(ex, "script"), &script, &sn) || sn == 0 || sn > AIC_MAX_MSG_BYTES / 2) {
            *fault_code = "invalid_argument"; set_err(err, err_cap, "invalid script"); return 0;
        }
        const aic_json_node_t *w = aic_json_obj_get(ex, "workdir");
        if (w) { const char *ws; size_t wn; if (!aic_json_get_str(w, &ws, &wn) || wn > 4096) { *fault_code = "invalid_argument"; set_err(err, err_cap, "invalid workdir"); return 0; } }
        const aic_json_node_t *sd = aic_json_obj_get(ex, "stdin");
        if (sd) { const char *ss; size_t sdn; if (!aic_json_get_str(sd, &ss, &sdn) || sdn > AIC_MAX_MSG_BYTES / 2) { *fault_code = "invalid_argument"; set_err(err, err_cap, "invalid stdin"); return 0; } }
        const aic_json_node_t *wm = aic_json_obj_get(ex, "wait_ms");
        if (wm) { int64_t wv; if (!aic_json_get_int64(wm, &wv) || wv < 0) { *fault_code = "invalid_argument"; set_err(err, err_cap, "invalid wait_ms"); return 0; } }
        return 1;
    }
    if (action_n == 2 && memcmp(action, "fs", 2) == 0) {
        if (!has_fs) { *fault_code = "invalid_argument"; set_err(err, err_cap, "fs action requires fs payload"); return 0; }
        const char *method; size_t mn; const char *faction = NULL; size_t fan = 0;
        if (!aic_json_get_str(aic_json_obj_get(fs, "method"), &method, &mn) || !aic_valid_cmd_name(method, mn)) {
            *fault_code = "invalid_argument"; set_err(err, err_cap, "invalid fs method"); return 0;
        }
        const aic_json_node_t *fan_node = aic_json_obj_get(fs, "action");
        if (fan_node) { if (!aic_json_get_str(fan_node, &faction, &fan)) { *fault_code = "invalid_argument"; return 0; } }
        const aic_json_node_t *args = aic_json_obj_get(fs, "args");
        if (!args || args->type != AIC_JSON_OBJ) { *fault_code = "invalid_argument"; set_err(err, err_cap, "args must be an object"); return 0; }
        if (mn == 4 && memcmp(method, "text", 4) == 0) {
            if (!aic_valid_cmd_name(faction, fan)) { *fault_code = "invalid_argument"; set_err(err, err_cap, "invalid text fs action"); return 0; }
        } else if (fan && fan > 0) {
            *fault_code = "invalid_argument"; set_err(err, err_cap, "fs action requires method=text"); return 0;
        }
        return 1;
    }
    if (action_n == 6 && memcmp(action, "cancel", 6) == 0) {
        const char *cs = NULL; size_t cn = 0;
        if (!cid || !aic_json_get_str(cid, &cs, &cn) || !aic_valid_req_id(cs, cn)) {
            *fault_code = "invalid_argument"; set_err(err, err_cap, "invalid cancel_id"); return 0;
        }
        return 1;
    }
    *fault_code = "unsupported"; set_err(err, err_cap, "Unknown transport action");
    (void)protocol_s; (void)protocol_n;
    return 0;
}

int aic_nats_verify_inbound(const char *msg_subject,
                            const char *wire, size_t wire_len,
                            const char *expected_host_id, const char *expected_uid,
                            const char *ktool_b64, int64_t now_ms,
                            aic_nonce_cache_t *nonces, int check_nonce,
                            aic_arena_t *arena, aic_jw_t *preimage_writer,
                            aic_inbound_req_t *out,
                            const char **fault_code, char *err_msg, size_t err_cap) {
    const char *fc_local = "invalid_argument";
    if (!fault_code) fault_code = &fc_local;
    *fault_code = "invalid_argument";
    memset(out, 0, sizeof(*out));
    if (!msg_subject || !wire || wire_len == 0 || wire_len > AIC_MAX_MSG_BYTES || !expected_host_id || !expected_uid || !ktool_b64) {
        *fault_code = "unauthorized"; set_err(err_msg, err_cap, "invalid input"); return 0;
    }
    aic_json_node_t *root = NULL;
    if (!aic_json_parse(wire, wire_len, arena, &root, err_msg, err_cap)) {
        set_err(err_msg, err_cap, "invalid JSON envelope"); return 0;
    }
    /* Populate request_id early so failure responses carry the caller's request_id (Go HandleNATS semantics) */
    const aic_json_node_t *req_node_early = aic_json_obj_get(root, "request");
    if (req_node_early && req_node_early->type == AIC_JSON_OBJ) {
        aic_json_get_str(aic_json_obj_get(req_node_early, "request_id"), &out->request_id, NULL);
    }

    /* Type check + canonical preimage build (also checks unknown keys) */
    if (!aic_nats_preimage_from_root(root, preimage_writer, err_msg, err_cap)) {
        set_err(err_msg, err_cap, "invalid envelope fields"); return 0;
    }

    const char *host_s; size_t host_n;
    const char *subj_s; size_t subj_n;
    const char *caller_s; size_t caller_n;
    const char *nonce_s; size_t nonce_n;
    if (!aic_json_get_str(aic_json_obj_get(root, "host_id"), &host_s, &host_n) ||
        !aic_json_get_str(aic_json_obj_get(root, "subject"), &subj_s, &subj_n) ||
        !aic_json_get_str(aic_json_obj_get(root, "caller"), &caller_s, &caller_n) ||
        !aic_json_get_str(aic_json_obj_get(root, "nonce"), &nonce_s, &nonce_n)) {
        *fault_code = "unauthorized"; set_err(err_msg, err_cap, "missing envelope identity"); return 0;
    }
    int64_t auth_until = 0, deadline = 0;
    if (!aic_json_get_int64(aic_json_obj_get(root, "authorization_until_ms"), &auth_until) ||
        !aic_json_get_int64(aic_json_obj_get(root, "deadline_ms"), &deadline)) {
        *fault_code = "unauthorized"; set_err(err_msg, err_cap, "missing envelope times"); return 0;
    }
    int grant_approved = 0;
    const aic_json_node_t *ga = aic_json_obj_get(root, "grant_approved");
    if (ga && !aic_json_get_bool(ga, &grant_approved)) { *fault_code = "invalid_argument"; return 0; }

    const char *scope_s = NULL; size_t scope_n = 0;
    const aic_json_node_t *sc = aic_json_obj_get(root, "scope");
    if (sc && (!aic_json_get_str(sc, &scope_s, &scope_n))) { *fault_code = "unauthorized"; set_err(err_msg, err_cap, "scope type"); return 0; }
    const char *origin_s = NULL; size_t origin_n = 0;
    const aic_json_node_t *or_n = aic_json_obj_get(root, "origin");
    if (or_n && (!aic_json_get_str(or_n, &origin_s, &origin_n))) { *fault_code = "unauthorized"; set_err(err_msg, err_cap, "origin type"); return 0; }

    const char *relay_s = NULL; size_t relay_n = 0;
    const aic_json_node_t *relay_node = aic_json_obj_get(root, "relay_host_id");
    if (relay_node && !aic_json_get_str(relay_node, &relay_s, &relay_n)) {
        *fault_code = "unauthorized"; set_err(err_msg, err_cap, "relay_host_id type"); return 0;
    }

    *fault_code = "unauthorized";
    if (relay_n > 0) { set_err(err_msg, err_cap, "ESP direct host cannot execute relay requests"); return 0; }
    if (scope_n > 0 && !str_eq(scope_s, scope_n, "fs")) { set_err(err_msg, err_cap, "invalid scope"); return 0; }
    if (origin_n > 0 && !aic_valid_req_id(origin_s, origin_n)) { set_err(err_msg, err_cap, "invalid origin"); return 0; }
    if (auth_until < deadline || auth_until > now_ms + AIC_AUTH_WINDOW_MS ||
        deadline <= now_ms - AIC_CLOCK_SLACK_MS || deadline > now_ms + AIC_DEADLINE_HORIZON_MS) {
        set_err(err_msg, err_cap, "envelope validity window rejected"); return 0;
    }
    if (!str_eq(host_s, host_n, expected_host_id) || host_n != strlen(expected_host_id) ||
        strcmp(msg_subject, subj_s) != 0) {
        set_err(err_msg, err_cap, "destination host/subject mismatch"); return 0;
    }
    if (!aic_valid_req_id(caller_s, caller_n) || !aic_valid_req_id(nonce_s, nonce_n)) {
        set_err(err_msg, err_cap, "invalid caller or nonce"); return 0;
    }
    /* subject must equal u.{caller}.hdn.{host}.tools.req */
    {
        char exp_subj[512];
        int en = snprintf(exp_subj, sizeof(exp_subj), "u.%.*s.hdn.%s.tools.req", (int)caller_n, caller_s, expected_host_id);
        if (en <= 0 || (size_t)en != subj_n || memcmp(exp_subj, subj_s, subj_n) != 0) {
            set_err(err_msg, err_cap, "caller does not match subject uid"); return 0;
        }
        if (strcmp(caller_s, expected_uid) != 0) {
            set_err(err_msg, err_cap, "caller does not own this device");
            *fault_code = "permission_denied";
            return 0;
        }
    }

    const char *sig_s = NULL; size_t sig_n = 0;
    if (!aic_json_get_str(aic_json_obj_get(root, "signature"), &sig_s, &sig_n)) {
        set_err(err_msg, err_cap, "signature must be string"); return 0;
    }
    char expected_sig[44];
    aic_nats_sign_preimage(ktool_b64, (const uint8_t *)preimage_writer->buf, preimage_writer->len, expected_sig);
    uint8_t got_mac[32], exp_mac[32];
    size_t gn = 0, en = 0;
    if (!aic_b64_decode(sig_s, sig_n, 1, got_mac, sizeof(got_mac), &gn) || gn != 32 ||
        !aic_b64_decode(expected_sig, 43, 1, exp_mac, sizeof(exp_mac), &en) || en != 32) {
        set_err(err_msg, err_cap, "invalid signature encoding"); return 0;
    }
    uint8_t diff = 0;
    for (int i = 0; i < 32; i++) diff |= (uint8_t)(got_mac[i] ^ exp_mac[i]);
    if (diff != 0) { set_err(err_msg, err_cap, "invalid request signature"); return 0; }

    /* Request.Protocol check */
    const aic_json_node_t *req = aic_json_obj_get(root, "request");
    const char *rprot = NULL; size_t rpn = 0;
    if (!req || !aic_json_get_str(aic_json_obj_get(req, "protocol"), &rprot, &rpn)) {
        *fault_code = "invalid_argument"; set_err(err_msg, err_cap, "request protocol missing"); return 0;
    }
    if (!str_eq(rprot, rpn, AIC_PROTOCOL_NAME)) {
        *fault_code = "unsupported"; set_err(err_msg, err_cap, "invalid request protocol"); return 0;
    }

    if (!validate_request_node(req, fault_code, err_msg, err_cap)) return 0;

    /* Fill out fields */
    aic_json_get_str(aic_json_obj_get(req, "request_id"), &out->request_id, NULL);
    aic_json_get_str(aic_json_obj_get(req, "action"), &out->action, NULL);
    out->nonce = nonce_s;
    out->origin = (origin_n > 0) ? origin_s : NULL;
    out->scope = (scope_n > 0) ? scope_s : NULL;
    out->grant_approved = grant_approved;
    out->deadline_ms = deadline;
    out->authorization_until_ms = auth_until;
    const aic_json_node_t *tnode = aic_json_obj_get(req, "timeout_ms");
    if (tnode) aic_json_get_int64(tnode, &out->timeout_ms);
    out->fs_args_node = NULL;
    if (strcmp(out->action, "exec") == 0) {
        const aic_json_node_t *ex = aic_json_obj_get(req, "exec");
        aic_json_get_str(aic_json_obj_get(ex, "script"), &out->script, NULL);
        aic_json_get_str(aic_json_obj_get(ex, "workdir"), &out->workdir, NULL);
        const aic_json_node_t *sn = aic_json_obj_get(ex, "stdin");
        if (sn) { size_t snl = 0; aic_json_get_str(sn, &out->stdin_data, &snl); out->stdin_len = snl; }
        const aic_json_node_t *nsn = aic_json_obj_get(ex, "nosandbox");
        if (nsn) aic_json_get_bool(nsn, &out->no_sandbox);
        const aic_json_node_t *wmn = aic_json_obj_get(ex, "wait_ms");
        if (wmn) aic_json_get_int64(wmn, &out->wait_ms);
    } else if (strcmp(out->action, "fs") == 0) {
        const aic_json_node_t *fs = aic_json_obj_get(req, "fs");
        aic_json_get_str(aic_json_obj_get(fs, "method"), &out->fs_method, NULL);
        aic_json_get_str(aic_json_obj_get(fs, "action"), &out->fs_action, NULL);
        out->fs_args_node = aic_json_obj_get(fs, "args");
    } else {
        aic_json_get_str(aic_json_obj_get(req, "cancel_id"), &out->cancel_id, NULL);
    }

    /* Replay check AFTER signature validation (like Go HandleNATS). Nonce strings in cache
     * must remain valid for window: caller passes nonces and we copy into fixed arena? To avoid
     * dangling arena pointers across requests, store nonce only via caller persistent cache. */
    if (check_nonce && nonces) {
        /* Use persistent slot storage: nonce strings copied into fixed static ring inside aic_nonce_cache? */
        /* Caller (ESP client) owns persistent nonce ring; host caller handles lifetime. */
        if (!aic_nonce_check_and_mark(nonces, nonce_s, deadline, now_ms)) {
            *fault_code = "unauthorized"; set_err(err_msg, err_cap, "duplicate nonce"); return 0;
        }
    }
    *fault_code = NULL;
    return 1;
}
