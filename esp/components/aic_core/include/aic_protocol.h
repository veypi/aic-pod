#pragma once

#include <stddef.h>
#include <stdint.h>

#include "aic_json.h"

#ifdef __cplusplus
extern "C" {
#endif

/* 线信封族标识（主版本族，与 Go protocol.ToolProtocol 一致，当前 "aic/1"）。
 * 主版本数字段与 AIC_CONNECT_PROTOCOL_VERSION 去掉 "aic/" 后的首段一致，由 test_core.c 锁定；
 * minor 升级只抬门禁最低版本，不改信封 protocol 与 HMAC 前缀。 */
#define AIC_PROTOCOL_NAME "aic/1"
#define AIC_PROTOCOL_HMAC_PREFIX AIC_PROTOCOL_NAME "\n"
#define AIC_PROTOCOL_HMAC_PREFIX_LEN (sizeof(AIC_PROTOCOL_HMAC_PREFIX) - 1u)
#define AIC_PROTOCOL_UPGRADE_MARKER "protocol_upgrade_required"

/* 完整协议版本标签校验与比较：入参必须是 "aic/x.y" 形式（带 "aic/" 前缀的点分数字段），
 * 比较时剥前缀数值逐段比（aic/1 < aic/1.1、aic/1.10 > aic/1.2、aic/1 == aic/1.0）。 */
int aic_protocol_version_label_valid(const char *label);
int aic_protocol_version_at_least(const char *client_ver, const char *min_ver);

/* Envelope validation constants matching core/protocol/hosts_nats.go */
#define AIC_CLOCK_SLACK_MS      (2LL * 60LL * 1000LL)        /* 2 min */
#define AIC_AUTH_WINDOW_MS      (32LL * 60LL * 1000LL)       /* 30 min + 2 min */
#define AIC_DEADLINE_HORIZON_MS (15LL * 60LL * 1000LL)       /* 15 min */

#define AIC_MAX_MSG_BYTES       (1u << 20)
#define AIC_NONCE_CACHE_CAP     128

typedef struct {
    char nonce[AIC_NONCE_CACHE_CAP][129]; /* fixed slots: independent of per-request arena lifetime */
    int64_t deadline_ms[AIC_NONCE_CACHE_CAP];
    int next_idx;
} aic_nonce_cache_t;

void aic_nonce_cache_init(aic_nonce_cache_t *c);
/* Returns 1 and records nonce (with its deadline) if unseen; 0 if duplicate/empty.
 * Caller serializes access if shared across threads. */
int aic_nonce_check_and_mark(aic_nonce_cache_t *c, const char *nonce,
                             int64_t nonce_deadline_ms, int64_t now_ms);

int aic_valid_req_id(const char *s, size_t n);   /* ^[A-Za-z0-9_:-]{1,128}$ */
int aic_valid_cmd_name(const char *s, size_t n); /* ^[a-z][a-zA-Z0-9_.-]{0,63}$ */

/* Derive K_tool string = base64url_raw(HKDF-SHA256(secret, salt=host_id, info="aic/host/tool-request/v1")).
 * out_buf must be >= 44 bytes; on success returns 1 and writes 43 chars + NUL. */
int aic_derive_ktool_b64(const char *secret, size_t secret_len,
                         const char *host_id, char out_b64[44]);

/* Build exact Go json.Marshal preimage (NatsRequest with signature="") from parsed root.
 * Returns 1 on success, 0 on invalid field type / writer overflow (error string filled). */
int aic_nats_preimage_from_root(const aic_json_node_t *root, aic_jw_t *out,
                                char *err, size_t err_cap);

typedef struct {
    /* Envelope fields (pointers into arena, NUL-terminated) */
    const char *origin;         /* may be NULL */
    const char *scope;          /* may be NULL */
    const char *nonce;
    int grant_approved;
    int64_t deadline_ms;
    int64_t authorization_until_ms;
    /* Request fields */
    const char *request_id;
    const char *action;         /* "exec" | "fs" | "cancel" */
    /* exec */
    const char *script;
    const char *workdir;        /* NULL or arena string */
    const char *stdin_data;     /* NULL or arena string */
    size_t stdin_len;
    int no_sandbox;
    int64_t wait_ms;
    /* fs */
    const char *fs_method;
    const char *fs_action;
    const aic_json_node_t *fs_args_node; /* ARGS object node for serialization */
    /* cancel */
    const char *cancel_id;
    /* budget */
    int64_t timeout_ms;
} aic_inbound_req_t;

/* Full server->device verification matching Go HandleNATS + NatsVerify + Decode(DisallowUnknownFields):
 * subject match, identity, time window, HMAC signature, Request.Validate.
 * On failure returns 0 and fills fault_code ("unauthorized" | "invalid_argument" | "unsupported" | "permission_denied")
 * and err_msg. */
int aic_nats_verify_inbound(const char *msg_subject,
                            const char *wire, size_t wire_len,
                            const char *expected_host_id, const char *expected_uid,
                            const char *ktool_b64, int64_t now_ms,
                            aic_nonce_cache_t *nonces, int check_nonce,
                            aic_arena_t *arena, aic_jw_t *preimage_writer,
                            aic_inbound_req_t *out,
                            const char **fault_code, char *err_msg, size_t err_cap);

/* Build strict protocol.Response JSON for exec Output (only content + attrs.exit_code[:truncated] keys). */
int aic_build_exec_response(const char *request_id, const char *content, size_t content_len,
                            int exit_code, int truncated, aic_jw_t *out);

/* Build strict protocol.Response JSON for a Fault {code, message}. */
int aic_build_fault_response(const char *request_id, const char *code, const char *message, aic_jw_t *out);

int aic_build_cancel_response(const char *request_id, aic_jw_t *out);

/* Compute expected signature (base64url raw, 43 chars + NUL) for canonical preimage with ktool_b64 key. */
void aic_nats_sign_preimage(const char *ktool_b64, const uint8_t *preimage, size_t len, char out_sig[44]);

#ifdef __cplusplus
}
#endif
