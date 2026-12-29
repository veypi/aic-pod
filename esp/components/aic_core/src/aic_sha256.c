#include "aic_sha256.h"

#include <string.h>

static const uint32_t K[64] = {
    0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
    0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
    0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
    0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
    0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
    0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
    0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
    0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
};

static uint32_t rotr(uint32_t x, unsigned n) { return (x >> n) | (x << (32 - n)); }

static void sha256_compress(aic_sha256_ctx_t *ctx, const uint8_t block[64]) {
    uint32_t w[64];
    for (int i = 0; i < 16; i++) {
        w[i] = ((uint32_t)block[i * 4] << 24) | ((uint32_t)block[i * 4 + 1] << 16) |
               ((uint32_t)block[i * 4 + 2] << 8) | block[i * 4 + 3];
    }
    for (int i = 16; i < 64; i++) {
        uint32_t s0 = rotr(w[i - 15], 7) ^ rotr(w[i - 15], 18) ^ (w[i - 15] >> 3);
        uint32_t s1 = rotr(w[i - 2], 17) ^ rotr(w[i - 2], 19) ^ (w[i - 2] >> 10);
        w[i] = w[i - 16] + s0 + w[i - 7] + s1;
    }
    uint32_t a = ctx->state[0], b = ctx->state[1], c = ctx->state[2], d = ctx->state[3];
    uint32_t e = ctx->state[4], f = ctx->state[5], g = ctx->state[6], h = ctx->state[7];
    for (int i = 0; i < 64; i++) {
        uint32_t S1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25);
        uint32_t ch = (e & f) ^ ((~e) & g);
        uint32_t t1 = h + S1 + ch + K[i] + w[i];
        uint32_t S0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22);
        uint32_t maj = (a & b) ^ (a & c) ^ (b & c);
        uint32_t t2 = S0 + maj;
        h = g; g = f; f = e; e = d + t1; d = c; c = b; b = a; a = t1 + t2;
    }
    ctx->state[0] += a; ctx->state[1] += b; ctx->state[2] += c; ctx->state[3] += d;
    ctx->state[4] += e; ctx->state[5] += f; ctx->state[6] += g; ctx->state[7] += h;
}

void aic_sha256_init(aic_sha256_ctx_t *ctx) {
    static const uint32_t init[8] = {0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19};
    memcpy(ctx->state, init, sizeof(init));
    ctx->bitlen = 0;
    ctx->block_len = 0;
}

void aic_sha256_update(aic_sha256_ctx_t *ctx, const uint8_t *data, size_t len) {
    if (!len) return;
    ctx->bitlen += (uint64_t)len * 8;
    while (len > 0) {
        size_t take = 64 - ctx->block_len;
        if (take > len) take = len;
        memcpy(ctx->block + ctx->block_len, data, take);
        ctx->block_len += take;
        data += take;
        len -= take;
        if (ctx->block_len == 64) {
            sha256_compress(ctx, ctx->block);
            ctx->block_len = 0;
        }
    }
}

void aic_sha256_final(aic_sha256_ctx_t *ctx, uint8_t out[32]) {
    uint64_t bitlen = ctx->bitlen;
    uint8_t pad = 0x80;
    aic_sha256_update(ctx, &pad, 1);
    uint8_t zero = 0x00;
    while (ctx->block_len != 56) aic_sha256_update(ctx, &zero, 1);
    uint8_t lenbe[8];
    for (int i = 0; i < 8; i++) lenbe[i] = (uint8_t)(bitlen >> (56 - i * 8));
    /* append length without updating bitlen-dependent padding loop */
    ctx->bitlen = bitlen;
    memcpy(ctx->block + 56, lenbe, 8);
    sha256_compress(ctx, ctx->block);
    ctx->block_len = 0;
    for (int i = 0; i < 8; i++) {
        out[i * 4] = (uint8_t)(ctx->state[i] >> 24);
        out[i * 4 + 1] = (uint8_t)(ctx->state[i] >> 16);
        out[i * 4 + 2] = (uint8_t)(ctx->state[i] >> 8);
        out[i * 4 + 3] = (uint8_t)(ctx->state[i]);
    }
    memset(ctx->block, 0, sizeof(ctx->block));
}

void aic_sha256(const uint8_t *data, size_t len, uint8_t out[32]) {
    aic_sha256_ctx_t ctx;
    aic_sha256_init(&ctx);
    aic_sha256_update(&ctx, data, len);
    aic_sha256_final(&ctx, out);
}

static void hmac_init(aic_sha256_ctx_t *inner, aic_sha256_ctx_t *outer, const uint8_t *key, size_t key_len) {
    uint8_t k0[64];
    memset(k0, 0, sizeof(k0));
    if (key_len > 64) {
        aic_sha256(key, key_len, k0);
    } else {
        memcpy(k0, key, key_len);
    }
    uint8_t pad[64];
    for (int i = 0; i < 64; i++) pad[i] = k0[i] ^ 0x36;
    aic_sha256_init(inner);
    aic_sha256_update(inner, pad, 64);
    for (int i = 0; i < 64; i++) pad[i] = k0[i] ^ 0x5c;
    aic_sha256_init(outer);
    aic_sha256_update(outer, pad, 64);
    memset(k0, 0, sizeof(k0));
    memset(pad, 0, sizeof(pad));
}

void aic_hmac_sha256(const uint8_t *key, size_t key_len,
                     const uint8_t *data, size_t data_len, uint8_t out[32]) {
    aic_hmac_sha256_2(key, key_len, data, data_len, NULL, 0, out);
}

void aic_hmac_sha256_2(const uint8_t *key, size_t key_len,
                       const uint8_t *p1, size_t n1,
                       const uint8_t *p2, size_t n2, uint8_t out[32]) {
    aic_sha256_ctx_t inner, outer;
    uint8_t digest[32];
    hmac_init(&inner, &outer, key, key_len);
    aic_sha256_update(&inner, p1, n1);
    if (n2) aic_sha256_update(&inner, p2, n2);
    aic_sha256_final(&inner, digest);
    aic_sha256_update(&outer, digest, 32);
    aic_sha256_final(&outer, out);
}

int aic_hkdf_sha256(const uint8_t *ikm, size_t ikm_len,
                    const uint8_t *salt, size_t salt_len,
                    const uint8_t *info, size_t info_len,
                    uint8_t *out, size_t out_len) {
    if (out_len > 255 * 32 || (!ikm && ikm_len) || (!out && out_len)) return 0;
    uint8_t zeros[32] = {0};
    const uint8_t *salt_p = salt_len ? salt : zeros;
    size_t salt_n = salt_len ? salt_len : 32;
    uint8_t prk[32];
    aic_hmac_sha256(salt_p, salt_n, ikm, ikm_len, prk);
    uint8_t t[32];
    size_t t_len = 0, produced = 0;
    uint8_t counter = 1;
    while (produced < out_len) {
        aic_sha256_ctx_t inner, outer;
        uint8_t pad[64];
        for (int i = 0; i < 64; i++) pad[i] = (uint8_t)((i < 32 ? prk[i] : 0u) ^ 0x36);
        aic_sha256_init(&inner);
        aic_sha256_update(&inner, pad, 64);
        aic_sha256_update(&inner, t, t_len);
        if (info_len) aic_sha256_update(&inner, info, info_len);
        uint8_t c = counter++;
        aic_sha256_update(&inner, &c, 1);
        uint8_t digest[32];
        aic_sha256_final(&inner, digest);
        for (int i = 0; i < 64; i++) pad[i] = (uint8_t)((i < 32 ? prk[i] : 0u) ^ 0x5c);
        aic_sha256_init(&outer);
        aic_sha256_update(&outer, pad, 64);
        aic_sha256_update(&outer, digest, 32);
        aic_sha256_final(&outer, t);
        t_len = 32;
        size_t take = out_len - produced < 32 ? out_len - produced : 32;
        memcpy(out + produced, t, take);
        produced += take;
    }
    memset(prk, 0, sizeof(prk));
    memset(t, 0, sizeof(t));
    return 1;
}
