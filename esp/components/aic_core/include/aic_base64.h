#pragma once

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

/* Encode with standard or URL-safe alphabet; pad=0 produces raw (unpadded) form.
 * Returns bytes written (excluding trailing NUL), or 0 on buffer too small / bad arg. */
size_t aic_b64_encode(const uint8_t *in, size_t len, char *out, size_t out_cap,
                      int url_safe, int pad);

/* Strict base64 decode. url_safe selects '-'/'_' alphabet (accepts '+'/'/' too is NOT allowed).
 * Raw unpadded input is accepted when len % 4 is 2 or 3 (never 1). */
int aic_b64_decode(const char *in, size_t len, int url_safe,
                   uint8_t *out, size_t out_cap, size_t *out_len);

#ifdef __cplusplus
}
#endif
