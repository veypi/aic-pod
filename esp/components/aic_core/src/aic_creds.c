#include "aic_creds.h"

#include <stdlib.h>
#include <string.h>

#include "aic_base64.h"
#include "aic_json.h"

int aic_valid_owner_id(const char *s, size_t n) {
    if (!s || n != 32) return 0;
    for (size_t i = 0; i < n; i++) {
        char c = s[i];
        if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) return 0;
    }
    return 1;
}

int aic_valid_host_id(const char *s, size_t n) {
    if (!s || n != 36) return 0;
    if (!aic_valid_owner_id(s, 32)) return 0;
    for (size_t i = 32; i < 36; i++) if (s[i] < '0' || s[i] > '9') return 0;
    return !(s[32] == '0' && s[33] == '0' && s[34] == '0' && s[35] == '0');
}

int aic_creds_parse(const char *composite, aic_creds_t *out,
                    char *buf, size_t buf_cap) {
    if (!composite || !out || !buf) return 0;
    memset(out, 0, sizeof(*out));
    /* Trim ASCII whitespace like strings.TrimSpace */
    const char *s = composite;
    while (*s == ' ' || *s == '\t' || *s == '\r' || *s == '\n' || *s == '\f' || *s == '\v') s++;
    size_t total = strlen(s);
    while (total > 0) {
        char c = s[total - 1];
        if (c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v') total--;
        else break;
    }
    const char *dot1 = memchr(s, '.', total);
    if (!dot1) return 0;
    size_t host_n = (size_t)(dot1 - s);
    if (!aic_valid_host_id(s, host_n)) return 0;

    /* Remaining credential must have exactly 4 dot-separated parts */
    const char *cred = dot1 + 1;
    size_t cred_len = total - host_n - 1;
    size_t part_start[4], part_len[4];
    int np = 0;
    size_t cur = 0;
    for (size_t i = 0; i <= cred_len; i++) {
        if (i == cred_len || cred[i] == '.') {
            if (np >= 4) return 0;
            part_start[np] = cur;
            part_len[np] = i - cur;
            np++;
            cur = i + 1;
        }
    }
    if (np != 4) return 0;
    for (int i = 0; i < 4; i++) if (part_len[i] == 0) return 0;

    /* Decode JWT payload (part 1): use single heap block (payload + JSON arena) to keep stack tiny */
    if (part_len[1] > 8192) return 0;
    uint8_t *heap_blk = (uint8_t *)malloc(4096 + 24 * 1024);
    if (!heap_blk) return 0;
    uint8_t *payload = heap_blk;
    uint8_t *arena_buf = heap_blk + 4096;

    size_t plen = 0;
    if (!aic_b64_decode(cred + part_start[1], part_len[1], 1, payload, 4096, &plen)) { free(heap_blk); return 0; }

    aic_arena_t arena;
    aic_arena_init(&arena, arena_buf, 24 * 1024);
    aic_json_node_t *root = NULL;
    char err[96];
    if (!aic_json_parse((const char *)payload, plen, &arena, &root, err, sizeof(err))) { free(heap_blk); return 0; }

    const char *uid = NULL;
    size_t uid_len = 0;
    const aic_json_node_t *uid_node = aic_json_obj_get(root, "uid");
    if (uid_node && uid_node->type == AIC_JSON_STR && uid_node->len > 0) {
        if (!aic_json_get_str(uid_node, &uid, &uid_len)) { free(heap_blk); return 0; }
    } else {
        const aic_json_node_t *sub_node = aic_json_obj_get(root, "sub");
        if (sub_node) {
            if (!aic_json_get_str(sub_node, &uid, &uid_len)) { free(heap_blk); return 0; }
        }
    }
    int64_t ver_i64 = 0;
    const aic_json_node_t *type_node = aic_json_obj_get(root, "type");
    int type_ok = 1;
    if (type_node) {
        const char *type_s = NULL;
        size_t type_n = 0;
        if (!aic_json_get_str(type_node, &type_s, &type_n)) type_ok = 0;
        else if (type_n != 0 && !(type_n == 6 && memcmp(type_s, "static", 6) == 0)) type_ok = 0;
    }

    int ok = (aic_valid_owner_id(uid, uid_len) &&
              aic_json_get_int64(aic_json_obj_get(root, "ver"), &ver_i64) && ver_i64 > 0 &&
              type_ok && memcmp(uid, s, 32) == 0);
    if (ok) {
        memcpy(out->uid, uid, 32);
        out->uid[32] = '\0';
        out->ver = (uint64_t)ver_i64;
    }
    free(heap_blk);
    if (!ok) return 0;

    size_t at_len = part_len[0] + 1 + part_len[1] + 1 + part_len[2];
    size_t sec_len = part_len[3];
    if (at_len + 1 + sec_len + 1 > buf_cap) return 0;

    memcpy(out->host_id, s, 36);
    out->host_id[36] = '\0';

    char *p = buf;
    memcpy(p, cred + part_start[0], part_len[0]);
    p[part_len[0]] = '.';
    memcpy(p + part_len[0] + 1, cred + part_start[1], part_len[1]);
    p[part_len[0] + 1 + part_len[1]] = '.';
    memcpy(p + part_len[0] + 1 + part_len[1] + 1, cred + part_start[2], part_len[2]);
    out->auth_token = p;
    out->auth_token_len = at_len;
    p[at_len] = '\0';
    char *sp = p + at_len + 1;
    memcpy(sp, cred + part_start[3], sec_len);
    sp[sec_len] = '\0';
    out->secret = sp;
    out->secret_len = sec_len;
    return 1;
}
