#pragma once

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

/* Simple bump arena; all allocations and decoded strings live inside caller buffer. */
typedef struct {
    uint8_t *buf;
    size_t cap;
    size_t used;
} aic_arena_t;

void aic_arena_init(aic_arena_t *a, void *buf, size_t cap);
void *aic_arena_alloc(aic_arena_t *a, size_t n);
char *aic_arena_strndup(aic_arena_t *a, const char *s, size_t n);

typedef enum {
    AIC_JSON_NULL = 0,
    AIC_JSON_BOOL,
    AIC_JSON_NUM,
    AIC_JSON_STR,
    AIC_JSON_ARR,
    AIC_JSON_OBJ,
} aic_json_type_t;

typedef struct aic_json_node aic_json_node_t;
struct aic_json_node {
    aic_json_type_t type;
    int bool_val;
    const char *key;        /* set for object members */
    size_t key_len;
    const char *str;        /* STR: decoded NUL-terminated UTF-8; NUM: raw literal */
    size_t len;             /* STR/NUM byte length; OBJ/ARR child count */
    aic_json_node_t *first_child;
    aic_json_node_t *last_child;
    aic_json_node_t *next;
};

/* Strict single-value JSON parser (trailing non-whitespace rejected, max depth 32).
 * Decoded strings are NUL-terminated and never contain raw NUL bytes (reject \u0000 to keep C strings simple). */
int aic_json_parse(const char *s, size_t len, aic_arena_t *a,
                   aic_json_node_t **out_root, char *err, size_t err_cap);

const aic_json_node_t *aic_json_obj_get(const aic_json_node_t *obj, const char *key);
/* Returns 1 if key exists (regardless of value type), 0 if absent. */
int aic_json_has_key(const aic_json_node_t *obj, const char *key);
int aic_json_get_str(const aic_json_node_t *node, const char **out_s, size_t *out_len);
int aic_json_get_int64(const aic_json_node_t *node, int64_t *out);
int aic_json_get_bool(const aic_json_node_t *node, int *out);

/* Bounded string writer; sets failed=1 instead of overflowing on insufficient cap. */
typedef struct {
    char *buf;
    size_t cap;
    size_t len;
    int failed;
} aic_jw_t;

void aic_jw_init(aic_jw_t *w, char *buf, size_t cap);
void aic_jw_reset(aic_jw_t *w);
void aic_jw_raw(aic_jw_t *w, const char *s, size_t n);
void aic_jw_ch(aic_jw_t *w, char c);
/* Go encoding/json compatible string escaping (SetEscapeHTML=true default:
 * escapes < > & as \u00xx, control chars, U+2028/U+2029; emits non-ASCII UTF-8 raw). */
void aic_jw_str_go(aic_jw_t *w, const char *s, size_t n);
void aic_jw_int64(aic_jw_t *w, int64_t v);
/* Compact re-serialization of any parsed node preserving object key order and raw numbers. */
void aic_jw_node_compact_go(aic_jw_t *w, const aic_json_node_t *node);

/* Key:value helpers with automatic comma handling via int *first (init to 1). */
void aic_jw_field_prefix(aic_jw_t *w, int *first, const char *key);
void aic_jw_kv_str(aic_jw_t *w, int *first, const char *key, const char *val, size_t vlen);

#ifdef __cplusplus
}
#endif
