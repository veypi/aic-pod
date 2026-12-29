#pragma once

#include <stddef.h>
#include "esp_err.h"

#ifdef __cplusplus
extern "C" {
#endif

/* Fetch agent JSON (`name`, `ico`), download WebP avatar with device Bearer token, decode via libwebp
 * and bilinear-resize into out_rgb565 (out_px*out_px RGB565 native-endian pixels).
 * out_rgb565 must be caller-provided persistent buffer (used directly by LVGL image). */
esp_err_t agent_avatar_fetch_rgb565(const char *http_origin, const char *auth_token,
                                    const char *agent_id, int out_px,
                                    uint16_t *out_rgb565, char *out_name, size_t out_name_cap);

typedef struct {
    char id[64];
    char name[64];
    char ico[256];
} aic_agent_item_t;

/* Directly download WebP from agent ico URL/path (from list) and decode to out_px circular RGB565,
 * skipping the per-agent JSON fetch. */
esp_err_t agent_avatar_fetch_ico_rgb565(const char *http_origin, const char *auth_token,
                                       const char *ico_path, int out_px, uint16_t *out_rgb565);

/* Fetch `/api/ai/agents` list (paginated top items) for horizontal-swipe agent cycling. */
esp_err_t agent_list_fetch(const char *http_origin, const char *auth_token,
                           aic_agent_item_t *items, int max_items, int *out_count);

#ifdef __cplusplus
}
#endif
