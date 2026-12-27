#include "aic_nats_wire.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "aic_json.h"

void aic_nats_stream_init(aic_nats_stream_t *s, uint8_t *buf, size_t cap,
                          size_t max_msg_bytes, const aic_nats_cbs_t *cbs, void *user) {
    memset(s, 0, sizeof(*s));
    s->buf = buf;
    s->cap = cap;
    s->max_msg_bytes = max_msg_bytes ? max_msg_bytes : (256u * 1024u);
    if (cbs) s->cbs = *cbs;
    s->cbs.user = user ? user : s->cbs.user;
}

static void compact(aic_nats_stream_t *s) {
    if (s->start == 0) return;
    if (s->end > s->start) {
        memmove(s->buf, s->buf + s->start, s->end - s->start);
    }
    s->end -= s->start;
    s->start = 0;
}

/* Find \r\n starting from index pos within unprocessed region; returns line length (without CRLF) or -1 if incomplete. */
static long find_line_len(const uint8_t *b, size_t start, size_t end) {
    for (size_t i = start; i + 1 < end; i++) {
        if (b[i] == '\r' && b[i + 1] == '\n') return (long)(i - start);
    }
    return -1;
}

/* Parse space-separated tokens in a small line copy; max 16 tokens. */
static int split_words(char *line, char **words, int max_words) {
    int n = 0;
    char *p = line;
    while (*p && n < max_words) {
        while (*p == ' ' || *p == '\t') p++;
        if (!*p) break;
        words[n++] = p;
        while (*p && *p != ' ' && *p != '\t') p++;
        if (*p) { *p = '\0'; p++; }
    }
    return n;
}

static int process_one(aic_nats_stream_t *s) {
    uint8_t *b = s->buf + s->start;
    size_t avail = s->end - s->start;
    long ll = find_line_len(s->buf, s->start, s->end);
    if (ll < 0) {
        if (avail > 8192) { s->broken = 1; return -1; } /* NATS control line max ~8KB */
        return 0;
    }
    /* Temporary stack copy of control line (bounded 8KB -> avoid stack big: control lines are tiny except INFO).
     * Parse directly via token pointers into a small fixed buffer after handling INFO separately. */
    if ((size_t)ll == 4 && memcmp(b, "PING", 4) == 0) {
        s->start += (size_t)ll + 2;
        if (s->cbs.on_ping) s->cbs.on_ping(s->cbs.user);
        return 1;
    }
    if ((size_t)ll == 4 && memcmp(b, "PONG", 4) == 0) {
        s->start += (size_t)ll + 2;
        if (s->cbs.on_pong) s->cbs.on_pong(s->cbs.user);
        return 1;
    }
    if ((size_t)ll >= 4 && memcmp(b, "+OK", 3) == 0) {
        s->start += (size_t)ll + 2;
        return 1;
    }
    if ((size_t)ll >= 4 && memcmp(b, "-ERR", 4) == 0) {
        size_t n = (size_t)ll > 5 ? (size_t)ll - 5 : 0;
        if (s->cbs.on_err && n > 0) s->cbs.on_err((const char *)b + 5, n, s->cbs.user);
        s->start += (size_t)ll + 2;
        return 1;
    }
    if ((size_t)ll >= 4 && memcmp(b, "INFO", 4) == 0) {
        size_t body_off = ((size_t)ll > 5) ? 5 : (size_t)ll;
        size_t blen = (size_t)ll - body_off;
        if (s->cbs.on_info) s->cbs.on_info((const char *)b + body_off, blen, s->cbs.user);
        s->start += (size_t)ll + 2;
        return 1;
    }
    if ((size_t)ll >= 3 && memcmp(b, "MSG", 3) == 0) {
        /* Need payload line bytes after CRLF before advancing s->start past line */
        size_t after_line = s->start + (size_t)ll + 2;
        if (after_line >= s->end) return 0; /* header only so far */
        /* find second CRLF to know header boundary (already have), need nbytes token to check payload availability */
        /* Copy header words via small bounded buffer */
        char hdr[1024];
        if ((size_t)ll >= sizeof(hdr)) { s->broken = 1; return -1; }
        memcpy(hdr, b, (size_t)ll);
        hdr[ll] = '\0';
        char *words[8];
        int nw = split_words(hdr, words, 8);
        /* MSG <subject> <sid> [<reply>] <size> */
        if (nw != 4 && nw != 5) { s->broken = 1; return -1; }
        const char *subject = words[1];
        const char *reply = (nw == 5) ? words[3] : NULL;
        const char *szstr = (nw == 5) ? words[4] : words[3];
        char *endp = NULL;
        unsigned long long nbytes = strtoull(szstr, &endp, 10);
        if (!endp || *endp != '\0' || szstr[0] == '-') { s->broken = 1; return -1; }
        if (nbytes > s->max_msg_bytes) { s->broken = 1; return -1; }
        size_t total_needed = (size_t)((size_t)ll + 2) + (size_t)nbytes + 2;
        if (avail < total_needed) {
            if (total_needed > s->cap) { s->broken = 1; return -1; }
            return 0; /* wait for more bytes */
        }
        const uint8_t *payload = s->buf + after_line;
        if (s->buf[after_line + nbytes] != '\r' || s->buf[after_line + nbytes + 1] != '\n') {
            s->broken = 1; return -1;
        }
        /* Subject/reply strings must outlive callback: they are NUL-terminated in hdr (stack) which lives through callback! */
        if (s->cbs.on_msg) s->cbs.on_msg(subject, reply, payload, (size_t)nbytes, s->cbs.user);
        s->start += total_needed;
        return 1;
    }
    /* Unknown NATS verb (e.g. HMSG when headers enabled — we send protocol:1 so server won't use HMSG) */
    s->broken = 1;
    return -1;
}

int aic_nats_stream_feed(aic_nats_stream_t *s, const uint8_t *data, size_t len) {
    if (!s || s->broken || (!data && len)) return 0;
    compact(s);
    if (len > s->cap - s->end) {
        /* need more space than cap */
        s->broken = 1;
        return 0;
    }
    if (len) memcpy(s->buf + s->end, data, len);
    s->end += len;
    for (;;) {
        int r = process_one(s);
        if (r < 0) return 0;
        if (r == 0) break;
    }
    compact(s);
    return 1;
}

/* Simple JSON string escaper for ASCII tokens (NATS name/token are base64url/JWT safe, but escape properly anyway). */
static int append_json_escaped(char *out, size_t cap, size_t *pos, const char *s) {
    if (*pos + 1 >= cap) return 0;
    out[(*pos)++] = '"';
    for (const char *p = s; *p; p++) {
        unsigned char c = (unsigned char)*p;
        const char *rep = NULL;
        char small[8];
        if (c == '"') rep = "\\\"";
        else if (c == '\\') rep = "\\\\";
        else if (c == '\n') rep = "\\n";
        else if (c == '\r') rep = "\\r";
        else if (c == '\t') rep = "\\t";
        else if (c < 0x20) { snprintf(small, sizeof(small), "\\u%04x", (unsigned)c); rep = small; }
        if (rep) {
            size_t rl = strlen(rep);
            if (*pos + rl >= cap) return 0;
            memcpy(out + *pos, rep, rl);
            *pos += rl;
        } else {
            if (*pos + 1 >= cap) return 0;
            out[(*pos)++] = (char)c;
        }
    }
    if (*pos + 1 >= cap) return 0;
    out[(*pos)++] = '"';
    out[*pos] = '\0';
    return 1;
}

int aic_nats_format_connect_name(char *out, size_t cap, const char *instance) {
    if (!out || cap == 0 || !instance || !instance[0]) return 0;
    for (const char *p = instance; *p; p++) {
        if (*p == ' ' || *p == '\t' || *p == '\r' || *p == '\n') return 0;
    }
    int n = snprintf(out, cap, "aic/%s/%s", AIC_CONNECT_PROTOCOL_VERSION, instance);
    if (n < 0 || (size_t)n >= cap) {
        out[0] = '\0';
        return 0;
    }
    return n;
}

int aic_nats_build_connect(char *out, size_t cap, const char *name, const char *token) {
    size_t pos = 0;
    const char *pre = "CONNECT {\"verbose\":false,\"pedantic\":false,\"protocol\":1,\"lang\":\"c\",\"name\":";
    size_t pl = strlen(pre);
    if (pl >= cap) return 0;
    memcpy(out, pre, pl);
    pos = pl;
    if (!append_json_escaped(out, cap, &pos, name ? name : "aic-esp")) return 0;
    const char *mid = ",\"auth_token\":";
    size_t ml = strlen(mid);
    if (pos + ml >= cap) return 0;
    memcpy(out + pos, mid, ml);
    pos += ml;
    if (!append_json_escaped(out, cap, &pos, token ? token : "")) return 0;
    const char *tail = "}\r\n";
    size_t tl = strlen(tail);
    if (pos + tl >= cap) return 0;
    memcpy(out + pos, tail, tl);
    pos += tl;
    out[pos] = '\0';
    return (int)pos;
}

int aic_nats_build_pub(char *out, size_t cap, const char *subject, const char *reply,
                       const uint8_t *payload, size_t payload_len) {
    if (!subject || !out) return 0;
    size_t hdr_len = reply ? (size_t)snprintf(out, cap, "PUB %s %s %u\r\n", subject, reply, (unsigned)payload_len)
                           : (size_t)snprintf(out, cap, "PUB %s %u\r\n", subject, (unsigned)payload_len);
    if (hdr_len >= cap || hdr_len + payload_len + 2 > cap) return 0;
    if (payload_len) memcpy(out + hdr_len, payload, payload_len);
    out[hdr_len + payload_len] = '\r';
    out[hdr_len + payload_len + 1] = '\n';
    return (int)(hdr_len + payload_len + 2);
}

int aic_nats_build_sub(char *out, size_t cap, const char *subject, uint64_t sid) {
    if (!out) return 0;
    int n = snprintf(out, cap, "SUB %s %llu\r\n", subject, (unsigned long long)sid);
    if (n <= 0 || (size_t)n >= cap) return 0;
    return n;
}

int aic_nats_build_simple(char *out, size_t cap, const char *verb) {
    if (!out || !verb) return 0;
    int n = snprintf(out, cap, "%s\r\n", verb);
    if (n <= 0 || (size_t)n >= cap) return 0;
    return n;
}
