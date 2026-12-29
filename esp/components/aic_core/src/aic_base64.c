#include "aic_base64.h"

#include <string.h>

static const char STD_ALPH[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
static const char URL_ALPH[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";

size_t aic_b64_encode(const uint8_t *in, size_t len, char *out, size_t out_cap,
                      int url_safe, int pad) {
    if ((!in && len) || !out) return 0;
    const char *alph = url_safe ? URL_ALPH : STD_ALPH;
    size_t i = 0, o = 0;
    while (i + 3 <= len) {
        uint32_t v = ((uint32_t)in[i] << 16) | ((uint32_t)in[i + 1] << 8) | in[i + 2];
        if (o + 4 >= out_cap) return 0;
        out[o++] = alph[(v >> 18) & 0x3F];
        out[o++] = alph[(v >> 12) & 0x3F];
        out[o++] = alph[(v >> 6) & 0x3F];
        out[o++] = alph[v & 0x3F];
        i += 3;
    }
    size_t rem = len - i;
    if (rem == 1) {
        uint32_t v = (uint32_t)in[i] << 16;
        if (o + (pad ? 4 : 2) >= out_cap) return 0;
        out[o++] = alph[(v >> 18) & 0x3F];
        out[o++] = alph[(v >> 12) & 0x3F];
        if (pad) { out[o++] = '='; out[o++] = '='; }
    } else if (rem == 2) {
        uint32_t v = ((uint32_t)in[i] << 16) | ((uint32_t)in[i + 1] << 8);
        if (o + (pad ? 4 : 3) >= out_cap) return 0;
        out[o++] = alph[(v >> 18) & 0x3F];
        out[o++] = alph[(v >> 12) & 0x3F];
        out[o++] = alph[(v >> 6) & 0x3F];
        if (pad) out[o++] = '=';
    }
    out[o] = '\0';
    return o;
}

static int dec_val(char c, int url_safe) {
    if (c >= 'A' && c <= 'Z') return c - 'A';
    if (c >= 'a' && c <= 'z') return c - 'a' + 26;
    if (c >= '0' && c <= '9') return c - '0' + 52;
    if (!url_safe) {
        if (c == '+') return 62;
        if (c == '/') return 63;
    } else {
        if (c == '-') return 62;
        if (c == '_') return 63;
    }
    return -1;
}

int aic_b64_decode(const char *in, size_t len, int url_safe,
                   uint8_t *out, size_t out_cap, size_t *out_len) {
    if (!in || !out || !out_len) return 0;
    *out_len = 0;
    if (len == 0) return 1;
    /* find padding (only at tail, max 2) */
    size_t body = len;
    size_t pads = 0;
    while (body > 0 && in[body - 1] == '=') {
        body--; pads++;
        if (pads > 2) return 0;
    }
    if (pads) {
        /* padded length must be multiple of 4 and pad count match body mod 4 */
        if (len % 4 != 0) return 0;
        if ((pads == 1 && body % 4 != 3) || (pads == 2 && body % 4 != 2)) return 0;
    } else {
        if (len % 4 == 1) return 0;
    }
    /* also reject '=' appearing inside body */
    size_t o = 0;
    size_t i = 0;
    while (i + 4 <= body) {
        int a = dec_val(in[i], url_safe), b = dec_val(in[i + 1], url_safe);
        int c = dec_val(in[i + 2], url_safe), d = dec_val(in[i + 3], url_safe);
        if (a < 0 || b < 0 || c < 0 || d < 0) return 0;
        if (o + 3 > out_cap) return 0;
        out[o++] = (uint8_t)((a << 2) | (b >> 4));
        out[o++] = (uint8_t)(((b & 0xF) << 4) | (c >> 2));
        out[o++] = (uint8_t)(((c & 3) << 6) | d);
        i += 4;
    }
    size_t rem = body - i;
    if (rem == 2) {
        int a = dec_val(in[i], url_safe), b = dec_val(in[i + 1], url_safe);
        if (a < 0 || b < 0) return 0;
        if (b & 0xF) return 0; /* non-canonical trailing bits (Go RawURLEncoding rejects? actually accepts; strict canonical is safe for server) */
        if (o + 1 > out_cap) return 0;
        out[o++] = (uint8_t)((a << 2) | (b >> 4));
    } else if (rem == 3) {
        int a = dec_val(in[i], url_safe), b = dec_val(in[i + 1], url_safe), c = dec_val(in[i + 2], url_safe);
        if (a < 0 || b < 0 || c < 0) return 0;
        if (c & 3) return 0;
        if (o + 2 > out_cap) return 0;
        out[o++] = (uint8_t)((a << 2) | (b >> 4));
        out[o++] = (uint8_t)(((b & 0xF) << 4) | (c >> 2));
    }
    *out_len = o;
    return 1;
}
