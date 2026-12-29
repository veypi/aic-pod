#pragma once

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

/* 平台要求的最低接入协议完整版本标签（形如 "aic/1" / "aic/1.1"），CONNECT name =
 * "<AIC_CONNECT_PROTOCOL_VERSION>/<instance>"（如 "aic/1/<host_id>"）；服务端剥掉 aic/ 后
 * 数值比较 client >= min，低于该值拒连。min=aic/1.1 时 aic/1 客户端被拒。 */
#define AIC_CONNECT_PROTOCOL_VERSION "aic/1"

/* Format "<AIC_CONNECT_PROTOCOL_VERSION>/<instance>" (e.g. "aic/1/<inst>") into out. Returns byte len or 0. */
int aic_nats_format_connect_name(char *out, size_t cap, const char *instance);

/* Pure-C incremental NATS text protocol stream parser + command builders.
 * Works on arbitrary byte chunks (partial TCP/WS frames, coalesced messages). */

typedef void (*aic_nats_info_cb)(const char *json_body, size_t len, void *user);
typedef void (*aic_nats_ping_cb)(void *user);
typedef void (*aic_nats_pong_cb)(void *user);
typedef void (*aic_nats_msg_cb)(const char *subject, const char *reply_or_null,
                                const uint8_t *payload, size_t payload_len, void *user);
typedef void (*aic_nats_err_cb)(const char *err_text, size_t len, void *user);

typedef struct {
    aic_nats_info_cb on_info;
    aic_nats_ping_cb on_ping;
    aic_nats_pong_cb on_pong;
    aic_nats_msg_cb on_msg;
    aic_nats_err_cb on_err;
    void *user;
} aic_nats_cbs_t;

typedef struct {
    uint8_t *buf;        /* linear byte buffer with head/tail compaction */
    size_t cap;
    size_t start;        /* index of first unprocessed byte */
    size_t end;          /* index of end of valid bytes */
    size_t max_msg_bytes; /* payload size ceiling (reject larger with protocol fault) */
    aic_nats_cbs_t cbs;
    int broken;          /* set on framing/protocol error or oversized frame */
} aic_nats_stream_t;

void aic_nats_stream_init(aic_nats_stream_t *s, uint8_t *buf, size_t cap,
                          size_t max_msg_bytes, const aic_nats_cbs_t *cbs, void *user);

/* Feed more bytes. Returns 1 if ok, 0 if stream broken (s->broken=1). Callbacks may run synchronously. */
int aic_nats_stream_feed(aic_nats_stream_t *s, const uint8_t *data, size_t len);

/* Build `CONNECT <json>\r\n` into out (returns byte len or 0 on overflow).
 * name/token are JSON-escaped via caller-provided string writer? Simple builder below escapes strings itself. */
int aic_nats_build_connect(char *out, size_t cap, const char *name, const char *token);

/* Build `PUB <subject> [<reply>] <len>\r\n<payload>\r\n` (payload binary-safe). Returns len or 0. */
int aic_nats_build_pub(char *out, size_t cap, const char *subject, const char *reply,
                       const uint8_t *payload, size_t payload_len);

int aic_nats_build_sub(char *out, size_t cap, const char *subject, uint64_t sid);
int aic_nats_build_simple(char *out, size_t cap, const char *verb); /* e.g. "PING", "PONG", "PING" -> "PING\r\n" */

#ifdef __cplusplus
}
#endif
