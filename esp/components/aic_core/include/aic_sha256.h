#pragma once

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct {
    uint32_t state[8];
    uint64_t bitlen;
    uint8_t block[64];
    size_t block_len;
} aic_sha256_ctx_t;

void aic_sha256_init(aic_sha256_ctx_t *ctx);
void aic_sha256_update(aic_sha256_ctx_t *ctx, const uint8_t *data, size_t len);
void aic_sha256_final(aic_sha256_ctx_t *ctx, uint8_t out[32]);
void aic_sha256(const uint8_t *data, size_t len, uint8_t out[32]);

void aic_hmac_sha256(const uint8_t *key, size_t key_len,
                     const uint8_t *data, size_t data_len, uint8_t out[32]);
void aic_hmac_sha256_2(const uint8_t *key, size_t key_len,
                       const uint8_t *p1, size_t n1,
                       const uint8_t *p2, size_t n2, uint8_t out[32]);

/* HKDF-SHA256 (RFC 5869), L <= 255*32. Returns 1 on success, 0 on bad args. */
int aic_hkdf_sha256(const uint8_t *ikm, size_t ikm_len,
                    const uint8_t *salt, size_t salt_len,
                    const uint8_t *info, size_t info_len,
                    uint8_t *out, size_t out_len);

#ifdef __cplusplus
}
#endif
