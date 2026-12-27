#include "aic_json.h"

#include <limits.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>

void aic_arena_init(aic_arena_t *a, void *buf, size_t cap) {
    a->buf = (uint8_t *)buf;
    a->cap = cap;
    a->used = 0;
}

void *aic_arena_alloc(aic_arena_t *a, size_t n) {
    size_t aligned = (a->used + 7u) & ~(size_t)7u;
    if (aligned > a->cap || n > a->cap - aligned) return NULL;
    void *p = a->buf + aligned;
    a->used = aligned + n;
    return p;
}

char *aic_arena_strndup(aic_arena_t *a, const char *s, size_t n) {
    char *p = (char *)aic_arena_alloc(a, n + 1);
    if (!p) return NULL;
    if (n) memcpy(p, s, n);
    p[n] = '\0';
    return p;
}

typedef struct {
    const char *s;
    size_t len;
    size_t pos;
    int depth;
    aic_arena_t *a;
    char *err;
    size_t err_cap;
    int failed;
} parser_t;

static void perr(parser_t *p, const char *msg) {
    if (p->failed) return;
    p->failed = 1;
    if (p->err && p->err_cap) {
        snprintf(p->err, p->err_cap, "%s at byte %u", msg, (unsigned)p->pos);
    }
}

static void skip_ws(parser_t *p) {
    while (p->pos < p->len) {
        char c = p->s[p->pos];
        if (c == ' ' || c == '\t' || c == '\n' || c == '\r') p->pos++;
        else break;
    }
}

static int hex4(const char *s, uint32_t *v) {
    uint32_t r = 0;
    for (int i = 0; i < 4; i++) {
        char c = s[i];
        uint32_t d;
        if (c >= '0' && c <= '9') d = (uint32_t)(c - '0');
        else if (c >= 'a' && c <= 'f') d = (uint32_t)(c - 'a' + 10);
        else if (c >= 'A' && c <= 'F') d = (uint32_t)(c - 'A' + 10);
        else return 0;
        r = (r << 4) | d;
    }
    *v = r;
    return 1;
}

static int utf8_put(uint8_t *dst, uint32_t cp) {
    if (cp <= 0x7F) { dst[0] = (uint8_t)cp; return 1; }
    if (cp <= 0x7FF) {
        dst[0] = (uint8_t)(0xC0 | (cp >> 6));
        dst[1] = (uint8_t)(0x80 | (cp & 0x3F));
        return 2;
    }
    if (cp <= 0xFFFF) {
        dst[0] = (uint8_t)(0xE0 | (cp >> 12));
        dst[1] = (uint8_t)(0x80 | ((cp >> 6) & 0x3F));
        dst[2] = (uint8_t)(0x80 | (cp & 0x3F));
        return 3;
    }
    dst[0] = (uint8_t)(0xF0 | (cp >> 18));
    dst[1] = (uint8_t)(0x80 | ((cp >> 12) & 0x3F));
    dst[2] = (uint8_t)(0x80 | ((cp >> 6) & 0x3F));
    dst[3] = (uint8_t)(0x80 | (cp & 0x3F));
    return 4;
}

static char *parse_string_raw(parser_t *p, size_t *out_len) {
    if (p->pos >= p->len || p->s[p->pos] != '"') { perr(p, "expected string"); return NULL; }
    p->pos++;
    size_t start = p->pos;
    /* First find closing quote so arena allocation is bounded by this string's raw length, not rest of doc. */
    size_t scan = p->pos;
    int closed = 0;
    while (scan < p->len) {
        unsigned char ch = (unsigned char)p->s[scan];
        if (ch == '"') { closed = 1; break; }
        if (ch < 0x20) { p->pos = scan; perr(p, "unescaped control char in string"); return NULL; }
        if (ch == '\\') {
            if (scan + 1 >= p->len) break;
            scan += 2;
        } else {
            scan++;
        }
    }
    if (!closed) { perr(p, "unterminated string"); return NULL; }
    size_t max_out = scan - start + 1;
    char *dst = (char *)aic_arena_alloc(p->a, max_out);
    if (!dst) { perr(p, "arena exhausted"); return NULL; }
    size_t o = 0;
    while (p->pos < p->len) {
        unsigned char c = (unsigned char)p->s[p->pos++];
        if (c == '"') {
            dst[o] = '\0';
            *out_len = o;
            return dst;
        }
        if (c < 0x20) { perr(p, "unescaped control char in string"); return NULL; }
        if (c != '\\') {
            dst[o++] = (char)c;
            continue;
        }
        if (p->pos >= p->len) break;
        char esc = p->s[p->pos++];
        switch (esc) {
            case '"': dst[o++] = '"'; break;
            case '\\': dst[o++] = '\\'; break;
            case '/': dst[o++] = '/'; break;
            case 'b': dst[o++] = '\b'; break;
            case 'f': dst[o++] = '\f'; break;
            case 'n': dst[o++] = '\n'; break;
            case 'r': dst[o++] = '\r'; break;
            case 't': dst[o++] = '\t'; break;
            case 'u': {
                if (p->pos + 4 > p->len) { perr(p, "truncated \\u escape"); return NULL; }
                uint32_t cp;
                if (!hex4(p->s + p->pos, &cp)) { perr(p, "bad hex in \\u escape"); return NULL; }
                p->pos += 4;
                if (cp == 0) { perr(p, "NUL character not allowed in string"); return NULL; }
                if (cp >= 0xD800 && cp <= 0xDBFF) {
                    if (p->pos + 6 > p->len || p->s[p->pos] != '\\' || p->s[p->pos + 1] != 'u') {
                        perr(p, "unpaired surrogate"); return NULL;
                    }
                    uint32_t lo;
                    if (!hex4(p->s + p->pos + 2, &lo) || lo < 0xDC00 || lo > 0xDFFF) {
                        perr(p, "invalid low surrogate"); return NULL;
                    }
                    p->pos += 6;
                    cp = 0x10000 + ((cp - 0xD800) << 10) + (lo - 0xDC00);
                } else if (cp >= 0xDC00 && cp <= 0xDFFF) {
                    perr(p, "unpaired low surrogate"); return NULL;
                }
                o += (size_t)utf8_put((uint8_t *)dst + o, cp);
                break;
            }
            default: perr(p, "invalid escape char"); return NULL;
        }
    }
    perr(p, "unterminated string");
    return NULL;
}

static aic_json_node_t *parse_value(parser_t *p) {
    if (p->failed || p->depth > 32) { perr(p, "max depth exceeded"); return NULL; }
    skip_ws(p);
    if (p->pos >= p->len) { perr(p, "unexpected end of JSON"); return NULL; }
    char c = p->s[p->pos];
    if (c == '{') {
        if (++p->depth > 32) { perr(p, "max depth exceeded"); return NULL; }
        p->pos++;
        aic_json_node_t *n = (aic_json_node_t *)aic_arena_alloc(p->a, sizeof(*n));
        if (!n) { perr(p, "arena exhausted"); return NULL; }
        memset(n, 0, sizeof(*n));
        n->type = AIC_JSON_OBJ;
        skip_ws(p);
        if (p->pos < p->len && p->s[p->pos] == '}') { p->pos++; p->depth--; return n; }
        for (;;) {
            skip_ws(p);
            size_t klen = 0;
            char *key = parse_string_raw(p, &klen);
            if (!key) return NULL;
            skip_ws(p);
            if (p->pos >= p->len || p->s[p->pos] != ':') { perr(p, "expected ':'"); return NULL; }
            p->pos++;
            aic_json_node_t *v = parse_value(p);
            if (!v) return NULL;
            v->key = key;
            v->key_len = klen;
            if (n->last_child) n->last_child->next = v; else n->first_child = v;
            n->last_child = v;
            n->len++;
            skip_ws(p);
            if (p->pos >= p->len) { perr(p, "unterminated object"); return NULL; }
            if (p->s[p->pos] == '}') { p->pos++; p->depth--; return n; }
            if (p->s[p->pos] != ',') { perr(p, "expected ',' or '}'"); return NULL; }
            p->pos++;
        }
    }
    if (c == '[') {
        if (++p->depth > 32) { perr(p, "max depth exceeded"); return NULL; }
        p->pos++;
        aic_json_node_t *n = (aic_json_node_t *)aic_arena_alloc(p->a, sizeof(*n));
        if (!n) { perr(p, "arena exhausted"); return NULL; }
        memset(n, 0, sizeof(*n));
        n->type = AIC_JSON_ARR;
        skip_ws(p);
        if (p->pos < p->len && p->s[p->pos] == ']') { p->pos++; p->depth--; return n; }
        for (;;) {
            aic_json_node_t *v = parse_value(p);
            if (!v) return NULL;
            if (n->last_child) n->last_child->next = v; else n->first_child = v;
            n->last_child = v;
            n->len++;
            skip_ws(p);
            if (p->pos >= p->len) { perr(p, "unterminated array"); return NULL; }
            if (p->s[p->pos] == ']') { p->pos++; p->depth--; return n; }
            if (p->s[p->pos] != ',') { perr(p, "expected ',' or ']'"); return NULL; }
            p->pos++;
        }
    }
    aic_json_node_t *n = (aic_json_node_t *)aic_arena_alloc(p->a, sizeof(*n));
    if (!n) { perr(p, "arena exhausted"); return NULL; }
    memset(n, 0, sizeof(*n));
    if (c == '"') {
        n->type = AIC_JSON_STR;
        n->str = parse_string_raw(p, &n->len);
        if (!n->str) return NULL;
        return n;
    }
    if (c == 't' && p->pos + 4 <= p->len && memcmp(p->s + p->pos, "true", 4) == 0) {
        p->pos += 4; n->type = AIC_JSON_BOOL; n->bool_val = 1; return n;
    }
    if (c == 'f' && p->pos + 5 <= p->len && memcmp(p->s + p->pos, "false", 5) == 0) {
        p->pos += 5; n->type = AIC_JSON_BOOL; n->bool_val = 0; return n;
    }
    if (c == 'n' && p->pos + 4 <= p->len && memcmp(p->s + p->pos, "null", 4) == 0) {
        p->pos += 4; n->type = AIC_JSON_NULL; return n;
    }
    if (c == '-' || (c >= '0' && c <= '9')) {
        size_t st = p->pos;
        if (p->s[p->pos] == '-') p->pos++;
        if (p->pos >= p->len) { perr(p, "bad number"); return NULL; }
        if (p->s[p->pos] == '0') {
            p->pos++;
            if (p->pos < p->len && p->s[p->pos] >= '0' && p->s[p->pos] <= '9') { perr(p, "leading zero in number"); return NULL; }
        } else if (p->s[p->pos] >= '1' && p->s[p->pos] <= '9') {
            while (p->pos < p->len && p->s[p->pos] >= '0' && p->s[p->pos] <= '9') p->pos++;
        } else { perr(p, "bad number"); return NULL; }
        if (p->pos < p->len && p->s[p->pos] == '.') {
            p->pos++;
            if (p->pos >= p->len || p->s[p->pos] < '0' || p->s[p->pos] > '9') { perr(p, "bad fraction"); return NULL; }
            while (p->pos < p->len && p->s[p->pos] >= '0' && p->s[p->pos] <= '9') p->pos++;
        }
        if (p->pos < p->len && (p->s[p->pos] == 'e' || p->s[p->pos] == 'E')) {
            p->pos++;
            if (p->pos < p->len && (p->s[p->pos] == '+' || p->s[p->pos] == '-')) p->pos++;
            if (p->pos >= p->len || p->s[p->pos] < '0' || p->s[p->pos] > '9') { perr(p, "bad exponent"); return NULL; }
            while (p->pos < p->len && p->s[p->pos] >= '0' && p->s[p->pos] <= '9') p->pos++;
        }
        n->type = AIC_JSON_NUM;
        n->len = p->pos - st;
        n->str = (const char *)p->s + st;
        return n;
    }
    perr(p, "unexpected JSON token");
    return NULL;
}

int aic_json_parse(const char *s, size_t len, aic_arena_t *a,
                   aic_json_node_t **out_root, char *err, size_t err_cap) {
    if (!s || !out_root || !a) return 0;
    *out_root = NULL;
    parser_t p = {.s = s, .len = len, .pos = 0, .depth = 0, .a = a, .err = err, .err_cap = err_cap, .failed = 0};
    skip_ws(&p);
    aic_json_node_t *root = parse_value(&p);
    if (!root || p.failed) return 0;
    skip_ws(&p);
    if (p.pos != p.len) { perr(&p, "trailing data after JSON value"); return 0; }
    *out_root = root;
    return 1;
}

const aic_json_node_t *aic_json_obj_get(const aic_json_node_t *obj, const char *key) {
    if (!obj || obj->type != AIC_JSON_OBJ || !key) return NULL;
    size_t klen = strlen(key);
    const aic_json_node_t *found = NULL;
    for (const aic_json_node_t *c = obj->first_child; c; c = c->next) {
        if (c->key_len == klen && memcmp(c->key, key, klen) == 0) found = c; /* last wins like Go */
    }
    return found;
}

int aic_json_has_key(const aic_json_node_t *obj, const char *key) {
    return aic_json_obj_get(obj, key) != NULL;
}

int aic_json_get_str(const aic_json_node_t *node, const char **out_s, size_t *out_len) {
    if (!node || node->type != AIC_JSON_STR) return 0;
    if (out_s) *out_s = node->str;
    if (out_len) *out_len = node->len;
    return 1;
}

int aic_json_get_int64(const aic_json_node_t *node, int64_t *out) {
    if (!node || node->type != AIC_JSON_NUM || !node->str || node->len == 0) return 0;
    for (size_t i = 0; i < node->len; i++) {
        char c = node->str[i];
        if (i == 0 && c == '-') continue;
        if (c < '0' || c > '9') return 0; /* rejects float/exponent like Go int64 */
    }
    if (node->len > 19 && !(node->len == 20 && node->str[0] == '-')) return 0;
    int64_t v = 0;
    size_t i = 0;
    int neg = 0;
    if (node->str[0] == '-') { neg = 1; i = 1; }
    uint64_t uv = 0;
    for (; i < node->len; i++) {
        unsigned d = (unsigned)(node->str[i] - '0');
        if (uv > (UINT64_MAX - d) / 10) return 0;
        uv = uv * 10 + d;
    }
    if (!neg) {
        if (uv > (uint64_t)INT64_MAX) return 0;
        v = (int64_t)uv;
    } else {
        if (uv > (uint64_t)INT64_MAX + 1u) return 0;
        v = (uv == (uint64_t)INT64_MAX + 1u) ? INT64_MIN : -(int64_t)uv;
    }
    if (out) *out = v;
    return 1;
}

int aic_json_get_bool(const aic_json_node_t *node, int *out) {
    if (!node || node->type != AIC_JSON_BOOL) return 0;
    if (out) *out = node->bool_val;
    return 1;
}

void aic_jw_init(aic_jw_t *w, char *buf, size_t cap) {
    w->buf = buf; w->cap = cap; w->len = 0; w->failed = 0;
    if (buf && cap) buf[0] = '\0';
}

void aic_jw_reset(aic_jw_t *w) {
    w->len = 0; w->failed = 0;
    if (w->buf && w->cap) w->buf[0] = '\0';
}

void aic_jw_raw(aic_jw_t *w, const char *s, size_t n) {
    if (w->failed) return;
    if (n > w->cap || w->len >= w->cap || n > w->cap - w->len - 1) { w->failed = 1; return; }
    if (n) memcpy(w->buf + w->len, s, n);
    w->len += n;
    w->buf[w->len] = '\0';
}

void aic_jw_ch(aic_jw_t *w, char c) { aic_jw_raw(w, &c, 1); }

void aic_jw_str_go(aic_jw_t *w, const char *s, size_t n) {
    static const char HEX[] = "0123456789abcdef";
    aic_jw_ch(w, '"');
    for (size_t i = 0; i < n; i++) {
        unsigned char c = (unsigned char)s[i];
        switch (c) {
            case '"': aic_jw_raw(w, "\\\"", 2); break;
            case '\\': aic_jw_raw(w, "\\\\", 2); break;
            case '\n': aic_jw_raw(w, "\\n", 2); break;
            case '\r': aic_jw_raw(w, "\\r", 2); break;
            case '\t': aic_jw_raw(w, "\\t", 2); break;
            case '<': aic_jw_raw(w, "\\u003c", 6); break;
            case '>': aic_jw_raw(w, "\\u003e", 6); break;
            case '&': aic_jw_raw(w, "\\u0026", 6); break;
            default:
                if (c < 0x20) {
                    char esc[6] = {'\\', 'u', '0', '0', HEX[(c >> 4) & 0xF], HEX[c & 0xF]};
                    aic_jw_raw(w, esc, 6);
                } else if (c == 0xE2 && i + 2 < n && (unsigned char)s[i + 1] == 0x80 &&
                           ((unsigned char)s[i + 2] == 0xA8 || (unsigned char)s[i + 2] == 0xA9)) {
                    aic_jw_raw(w, (unsigned char)s[i + 2] == 0xA8 ? "\\u2028" : "\\u2029", 6);
                    i += 2;
                } else {
                    aic_jw_ch(w, (char)c);
                }
                break;
        }
    }
    aic_jw_ch(w, '"');
}

void aic_jw_int64(aic_jw_t *w, int64_t v) {
    char tmp[24];
    int n = snprintf(tmp, sizeof(tmp), "%lld", (long long)v);
    if (n > 0) aic_jw_raw(w, tmp, (size_t)n); else w->failed = 1;
}

void aic_jw_node_compact_go(aic_jw_t *w, const aic_json_node_t *node) {
    if (!node || w->failed) return;
    switch (node->type) {
        case AIC_JSON_NULL: aic_jw_raw(w, "null", 4); break;
        case AIC_JSON_BOOL: aic_jw_raw(w, node->bool_val ? "true" : "false", node->bool_val ? 4 : 5); break;
        case AIC_JSON_NUM: aic_jw_raw(w, node->str, node->len); break;
        case AIC_JSON_STR: aic_jw_str_go(w, node->str, node->len); break;
        case AIC_JSON_ARR:
            aic_jw_ch(w, '[');
            for (const aic_json_node_t *c = node->first_child; c; c = c->next) {
                if (c != node->first_child) aic_jw_ch(w, ',');
                aic_jw_node_compact_go(w, c);
            }
            aic_jw_ch(w, ']');
            break;
        case AIC_JSON_OBJ:
            aic_jw_ch(w, '{');
            for (const aic_json_node_t *c = node->first_child; c; c = c->next) {
                if (c != node->first_child) aic_jw_ch(w, ',');
                aic_jw_str_go(w, c->key, c->key_len);
                aic_jw_ch(w, ':');
                aic_jw_node_compact_go(w, c);
            }
            aic_jw_ch(w, '}');
            break;
    }
}

void aic_jw_field_prefix(aic_jw_t *w, int *first, const char *key) {
    if (!*first) aic_jw_ch(w, ',');
    *first = 0;
    aic_jw_str_go(w, key, strlen(key));
    aic_jw_ch(w, ':');
}

void aic_jw_kv_str(aic_jw_t *w, int *first, const char *key, const char *val, size_t vlen) {
    aic_jw_field_prefix(w, first, key);
    aic_jw_str_go(w, val ? val : "", val ? vlen : 0);
}
