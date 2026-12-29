#pragma once

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct {
    char host_id[37];            /* 36-char physical host id + NUL */
    char uid[33];                /* 32-char lowercase hex owner uid + NUL */
    uint64_t ver;                /* auth_keys version (>= 1) */
    const char *auth_token;      /* first 3 JWT segments, NUL-terminated inside buf */
    size_t auth_token_len;
    const char *secret;          /* 4th segment client_secret, NUL-terminated inside buf; NEVER sent on wire */
    size_t secret_len;
} aic_creds_t;

/* Parse "<36位host_id>.<vbase四段credential>" into caller storage.
 * buf holds auth_token (NUL) + secret (NUL); 2048 bytes is ample. Returns 1 on success. */
int aic_creds_parse(const char *composite, aic_creds_t *out,
                    char *buf, size_t buf_cap);

int aic_valid_host_id(const char *s, size_t n);
int aic_valid_owner_id(const char *s, size_t n);

#ifdef __cplusplus
}
#endif
