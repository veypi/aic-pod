#include "agent_avatar.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <math.h>

#include "esp_http_client.h"
#include "esp_heap_caps.h"
#include "esp_crt_bundle.h"
#include "esp_log.h"

#include "aic_json.h"
#include "webp/decode.h"

static const char *TAG = "avatar";

static void *xmem(size_t n) {
    void *p = heap_caps_malloc(n, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT);
    if (!p) p = heap_caps_malloc(n, MALLOC_CAP_8BIT);
    return p;
}

static uint8_t *http_get_bytes(const char *url, const char *bearer, size_t cap,
                               size_t *out_len, int *out_status) {
    *out_len = 0;
    *out_status = 0;
    uint8_t *buf = xmem(cap);
    if (!buf) return NULL;

    esp_http_client_config_t cfg = {
        .url = url,
        .method = HTTP_METHOD_GET,
        .timeout_ms = 15000,
        .buffer_size = 4096,
        .buffer_size_tx = 4096,
    };
    cfg.crt_bundle_attach = esp_crt_bundle_attach;

    esp_http_client_handle_t c = esp_http_client_init(&cfg);
    if (!c) { free(buf); return NULL; }
    if (bearer && bearer[0]) esp_http_client_set_header(c, "Authorization", bearer);

    size_t total = 0;
    int status = 0;
    if (esp_http_client_open(c, 0) == ESP_OK) {
        esp_http_client_fetch_headers(c);
        status = esp_http_client_get_status_code(c);
        if (status >= 200 && status < 300) {
            while (total < cap) {
                int r = esp_http_client_read(c, (char *)buf + total, (int)(cap - total > 16384 ? 16384 : cap - total));
                if (r <= 0) break;
                total += (size_t)r;
            }
        }
    }
    esp_http_client_cleanup(c);
    *out_status = status;
    if (status < 200 || status >= 300 || total == 0) {
        ESP_LOGW(TAG, "GET failed status=%d bytes=%u", status, (unsigned)total);
        free(buf);
        return NULL;
    }
    *out_len = total;
    return buf;
}

static uint16_t rgb_to_565(int r, int g, int b) {
    return (uint16_t)(((r & 0xF8) << 8) | ((g & 0xFC) << 3) | ((b >> 3) & 0x1F));
}

/* Download WebP from ico path/URL and decode DIRECTLY to out_px circular RGB565 over screen bg. */
static esp_err_t fetch_ico_decode(const char *http_origin, const char *bearer, const char *ico_path,
                                  int out_px, uint16_t *out_rgb565) {
    if (!ico_path || !ico_path[0]) return ESP_ERR_NOT_FOUND;
    char url[1400];
    if (strncmp(ico_path, "http://", 7) == 0 || strncmp(ico_path, "https://", 8) == 0) {
        snprintf(url, sizeof(url), "%s", ico_path);
    } else {
        snprintf(url, sizeof(url), "%s%s", http_origin, ico_path);
    }

    size_t wlen = 0;
    int status = 0;
    uint8_t *wbuf = http_get_bytes(url, bearer, 1024 * 1024, &wlen, &status);
    if (!wbuf) return ESP_FAIL;

    size_t rgba_size = (size_t)out_px * (size_t)out_px * 4;
    uint8_t *rgba = xmem(rgba_size);
    esp_err_t ret = ESP_FAIL;
    if (!rgba) { free(wbuf); return ESP_ERR_NO_MEM; }

    WebPDecoderConfig cfg;
    if (WebPInitDecoderConfig(&cfg) && WebPGetFeatures(wbuf, wlen, &cfg.input) == VP8_STATUS_OK) {
        cfg.options.use_scaling = 1;
        cfg.options.scaled_width = out_px;
        cfg.options.scaled_height = out_px;
        cfg.output.colorspace = MODE_RGBA;
        cfg.output.u.RGBA.rgba = rgba;
        cfg.output.u.RGBA.stride = out_px * 4;
        cfg.output.u.RGBA.size = rgba_size;
        cfg.output.is_external_memory = 1;

        if (WebPDecode(wbuf, wlen, &cfg) == VP8_STATUS_OK) {
            const float bg_r = 5.0f, bg_g = 8.0f, bg_b = 15.0f; /* #05080F */
            const float rad = (float)out_px * 0.5f - 0.5f;
            const float cc = ((float)out_px - 1.0f) * 0.5f;
            for (int y = 0; y < out_px; y++) {
                for (int x = 0; x < out_px; x++) {
                    const uint8_t *p = &rgba[((size_t)y * out_px + x) * 4];
                    float cdx = (float)x - cc, cdy = (float)y - cc;
                    float circle = (rad - sqrtf(cdx * cdx + cdy * cdy)) * 1.5f;
                    if (circle < 0.0f) circle = 0.0f;
                    if (circle > 1.0f) circle = 1.0f;
                    float pa = (float)p[3] / 255.0f;
                    float a_eff = pa * circle;
                    float r = p[0] * pa * circle + bg_r * (1.0f - a_eff);
                    float g = p[1] * pa * circle + bg_g * (1.0f - a_eff);
                    float b = p[2] * pa * circle + bg_b * (1.0f - a_eff);
                    out_rgb565[y * out_px + x] = rgb_to_565((int)(r + 0.5f), (int)(g + 0.5f), (int)(b + 0.5f));
                }
            }
            ret = ESP_OK;
        }
    }
    free(rgba);
    free(wbuf);
    return ret;
}

esp_err_t agent_avatar_fetch_ico_rgb565(const char *http_origin, const char *auth_token,
                                       const char *ico_path, int out_px, uint16_t *out_rgb565) {
    if (!http_origin || !ico_path || !out_rgb565 || out_px <= 0) return ESP_ERR_INVALID_ARG;
    char bearer[1200];
    snprintf(bearer, sizeof(bearer), "Bearer %s", auth_token ? auth_token : "");
    return fetch_ico_decode(http_origin, bearer, ico_path, out_px, out_rgb565);
}

esp_err_t agent_avatar_fetch_rgb565(const char *http_origin, const char *auth_token,
                                    const char *agent_id, int out_px,
                                    uint16_t *out_rgb565, char *out_name, size_t out_name_cap) {
    if (!http_origin || !out_rgb565 || !agent_id || !agent_id[0] || out_px <= 0) return ESP_ERR_INVALID_ARG;

    char url[1200], bearer[1200], ico[512] = {0}, name[96] = "";
    snprintf(url, sizeof(url), "%s/api/ai/agents/%s", http_origin, agent_id);
    snprintf(bearer, sizeof(bearer), "Bearer %s", auth_token ? auth_token : "");

    char *arena = xmem(48 * 1024);
    if (!arena) return ESP_ERR_NO_MEM;
    size_t jlen = 0;
    int status = 0;
    uint8_t *jbuf = http_get_bytes(url, bearer, 128 * 1024, &jlen, &status);
    if (!jbuf) { free(arena); return ESP_FAIL; }

    aic_arena_t ar;
    aic_arena_init(&ar, arena, 48 * 1024);
    aic_json_node_t *root = NULL;
    char err[64];
    if (aic_json_parse((const char *)jbuf, jlen, &ar, &root, err, sizeof(err)) && root && root->type == AIC_JSON_OBJ) {
        const aic_json_node_t *n = aic_json_obj_get(root, "name");
        if (n && n->type == AIC_JSON_STR && n->len < sizeof(name)) {
            memcpy(name, n->str, n->len);
            name[n->len] = '\0';
        }
        const aic_json_node_t *ic = aic_json_obj_get(root, "ico");
        if (ic && ic->type == AIC_JSON_STR && ic->len < sizeof(ico)) {
            memcpy(ico, ic->str, ic->len);
            ico[ic->len] = '\0';
        }
    }
    free(jbuf);
    free(arena);

    if (out_name && out_name_cap > 0 && name[0]) snprintf(out_name, out_name_cap, "%s", name);
    if (!ico[0]) return ESP_ERR_NOT_FOUND;
    return fetch_ico_decode(http_origin, bearer, ico, out_px, out_rgb565);
}

static void copy_str_field(char *dst, size_t cap, const aic_json_node_t *obj, const char *key) {
    if (!cap) return;
    dst[0] = '\0';
    const aic_json_node_t *n = aic_json_obj_get(obj, key);
    if (n && n->type == AIC_JSON_STR && n->len < cap) {
        memcpy(dst, n->str, n->len);
        dst[n->len] = '\0';
    }
}

esp_err_t agent_list_fetch(const char *http_origin, const char *auth_token,
                           aic_agent_item_t *items, int max_items, int *out_count) {
    if (!http_origin || !items || max_items <= 0 || !out_count) return ESP_ERR_INVALID_ARG;
    *out_count = 0;

    char url[1400], bearer[1200];
    snprintf(url, sizeof(url), "%s/api/ai/agents?size=50", http_origin);
    snprintf(bearer, sizeof(bearer), "Bearer %s", auth_token ? auth_token : "");

    size_t jlen = 0;
    int status = 0;
    uint8_t *jbuf = http_get_bytes(url, bearer, 512 * 1024, &jlen, &status);
    if (!jbuf) return ESP_FAIL;

    char *arena = xmem(512 * 1024);
    if (!arena) { free(jbuf); return ESP_ERR_NO_MEM; }
    aic_arena_t ar;
    aic_arena_init(&ar, arena, 512 * 1024);
    aic_json_node_t *root = NULL;
    char err[64];
    int ok = aic_json_parse((const char *)jbuf, jlen, &ar, &root, err, sizeof(err)) && root && root->type == AIC_JSON_OBJ;
    free(jbuf);
    if (!ok) { free(arena); return ESP_FAIL; }

    const aic_json_node_t *arr = aic_json_obj_get(root, "items");
    int count = 0;
    if (arr && arr->type == AIC_JSON_ARR) {
        for (const aic_json_node_t *it = arr->first_child; it && count < max_items; it = it->next) {
            if (it->type != AIC_JSON_OBJ) continue;
            aic_agent_item_t tmp;
            copy_str_field(tmp.id, sizeof(tmp.id), it, "id");
            copy_str_field(tmp.name, sizeof(tmp.name), it, "name");
            copy_str_field(tmp.ico, sizeof(tmp.ico), it, "ico");
            if (!tmp.id[0]) continue;
            items[count++] = tmp;
        }
    }
    free(arena);
    *out_count = count;
    ESP_LOGI(TAG, "agent list fetched: %d items", count);
    return count > 0 ? ESP_OK : ESP_ERR_NOT_FOUND;
}
