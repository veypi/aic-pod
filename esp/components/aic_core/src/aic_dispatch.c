#include "aic_dispatch.h"

#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "aic_protocol.h"

static const aic_cmd_entry_t *find_cmd(const aic_dispatcher_t *d, const char *name) {
    for (int i = 0; i < d->count; i++) {
        if (strcmp(d->entries[i].name, name) == 0) return &d->entries[i];
    }
    return NULL;
}

static int builtin_commands_run(aic_cmd_ctx_t *ctx) {
    aic_dispatcher_t *d = (aic_dispatcher_t *)ctx->user;
    const char *sub = aic_cmd_pos(ctx, 0);
    if (sub && strcmp(sub, "info") == 0) {
        const char *target = aic_cmd_pos(ctx, 1);
        if (!target) { aic_cmd_puts(ctx, "usage: commands info <name>\n"); return 2; }
        const aic_cmd_entry_t *e = find_cmd(d, target);
        if (!e) { aic_cmd_printf(ctx, "unknown command: %s\n", target); return 127; }
        aic_cmd_printf(ctx, "%s - %s\n", e->name, e->help ? e->help : "");
        return 0;
    }
    if (sub && strcmp(sub, "help") == 0) {
        aic_cmd_puts(ctx, "Single embedded command per exec call (no shell pipes/redirection). Discover with `commands` or `<cmd> --help`.\n");
    }
    for (int i = 0; i < d->count; i++) {
        aic_cmd_printf(ctx, "%s - %s\n", d->entries[i].name, d->entries[i].help ? d->entries[i].help : "");
    }
    return 0;
}

void aic_dispatcher_init(aic_dispatcher_t *d) {
    memset(d, 0, sizeof(*d));
    aic_cmd_entry_t builtin = {
        .name = "commands",
        .help = "List registered commands on this device, or `commands info <name>` for details",
        .run = builtin_commands_run,
        .user = d,
    };
    aic_cmd_register(d, &builtin);
}

int aic_cmd_register(aic_dispatcher_t *d, const aic_cmd_entry_t *entry) {
    if (!d || !entry || !entry->name || !entry->run) return 0;
    size_t nl = strlen(entry->name);
    if (!aic_valid_cmd_name(entry->name, nl)) return 0;
    for (int i = 0; i < d->count; i++) {
        if (strcmp(d->entries[i].name, entry->name) == 0) return 0;
    }
    if (d->count >= AIC_MAX_CMDS) return 0;
    d->entries[d->count++] = *entry;
    return 1;
}

void aic_cmd_write(aic_cmd_ctx_t *ctx, const char *data, size_t n) {
    if (ctx->_out_len >= ctx->_out_cap) { ctx->_out_truncated = 1; return; }
    if (n > ctx->_out_cap - ctx->_out_len) {
        n = ctx->_out_cap - ctx->_out_len;
        ctx->_out_truncated = 1;
    }
    if (n) memcpy(ctx->_out_buf + ctx->_out_len, data, n);
    ctx->_out_len += n;
    ctx->_out_buf[ctx->_out_len] = '\0';
}

void aic_cmd_puts(aic_cmd_ctx_t *ctx, const char *s) {
    if (s) aic_cmd_write(ctx, s, strlen(s));
}

void aic_cmd_printf(aic_cmd_ctx_t *ctx, const char *fmt, ...) {
    char tmp[512];
    va_list ap;
    va_start(ap, fmt);
    int n = vsnprintf(tmp, sizeof(tmp), fmt, ap);
    va_end(ap);
    if (n <= 0) return;
    size_t len = (size_t)n < sizeof(tmp) ? (size_t)n : sizeof(tmp) - 1;
    aic_cmd_write(ctx, tmp, len);
}

int aic_cmd_was_truncated(const aic_cmd_ctx_t *ctx) { return ctx->_out_truncated; }
bool aic_cmd_is_cancelled(const aic_cmd_ctx_t *ctx) {
    return ctx->is_cancelled ? ctx->is_cancelled(ctx->cancel_ctx) : false;
}

static int is_bool_flag(const char *s) {
    static const char *const bools[] = {"--json", "--help", "-h", "--no-sandbox", "--force", "--recursive"};
    for (size_t i = 0; i < sizeof(bools) / sizeof(bools[0]); i++) {
        if (strcmp(s, bools[i]) == 0) return 1;
    }
    return 0;
}

static int is_value_of_prev(const aic_cmd_ctx_t *ctx, int i) {
    if (i <= 1) return 0;
    const char *prev = ctx->argv[i - 1];
    if (strncmp(prev, "--", 2) != 0 || strlen(prev) <= 2) return 0;
    if (strchr(prev, '=') || is_bool_flag(prev)) return 0;
    return 1;
}

const char *aic_cmd_flag(const aic_cmd_ctx_t *ctx, const char *flag) {
    if (!ctx || !flag) return NULL;
    size_t fl = strlen(flag);
    for (int i = 1; i < ctx->argc; i++) {
        const char *a = ctx->argv[i];
        if (strncmp(a, flag, fl) == 0) {
            if (a[fl] == '=') return a + fl + 1;
            if (a[fl] == '\0' && i + 1 < ctx->argc && !is_bool_flag(a)) {
                const char *next = ctx->argv[i + 1];
                if (strncmp(next, "--", 2) != 0) return next;
            }
        }
    }
    return NULL;
}

int aic_cmd_has_flag(const aic_cmd_ctx_t *ctx, const char *flag) {
    if (!ctx || !flag) return 0;
    size_t fl = strlen(flag);
    for (int i = 1; i < ctx->argc; i++) {
        if (strncmp(ctx->argv[i], flag, fl) == 0 &&
            (ctx->argv[i][fl] == '\0' || ctx->argv[i][fl] == '=')) return 1;
    }
    return 0;
}

const char *aic_cmd_pos(const aic_cmd_ctx_t *ctx, int index) {
    if (!ctx || index < 0) return NULL;
    int n = 0;
    for (int i = 1; i < ctx->argc; i++) {
        const char *a = ctx->argv[i];
        if (strncmp(a, "--", 2) == 0) continue;
        if (is_value_of_prev(ctx, i)) continue;
        if (n == index) return a;
        n++;
    }
    return NULL;
}

int aic_cmd_pos_count(const aic_cmd_ctx_t *ctx) {
    int n = 0;
    while (aic_cmd_pos(ctx, n) != NULL) n++;
    return n;
}

static void set_fault(aic_exec_outcome_t *out, const char *code, const char *msg) {
    out->is_fault = 1;
    out->fault_code = code;
    size_t n = strlen(msg);
    if (n >= sizeof(out->fault_msg)) n = sizeof(out->fault_msg) - 1;
    memcpy(out->fault_msg, msg, n);
    out->fault_msg[n] = '\0';
}

/* Tokenize in place. Guaranteed invariant: write position tpos <= read position i (never writes ahead of unread input). */
static int tokenize(char *src, size_t src_cap, const char **argv, int *out_argc, char *err, size_t err_cap) {
    size_t slen = strlen(src);
    size_t start = 0, end = slen;
    while (start < end && (src[start] == ' ' || src[start] == '\t' || src[start] == '\r' || src[start] == '\n')) start++;
    while (end > start && (src[end - 1] == ' ' || src[end - 1] == '\t' || src[end - 1] == '\r' || src[end - 1] == '\n')) end--;
    if (start == end) { snprintf(err, err_cap, "script is empty"); return -1; }

    size_t tpos = 0;
    int argc = 0;
    size_t i = start;
    while (i < end) {
        while (i < end && (src[i] == ' ' || src[i] == '\t')) i++;
        if (i >= end) break;
        if (argc >= AIC_MAX_CMD_ARGS) { snprintf(err, err_cap, "too many arguments"); return -1; }
        if (tpos >= src_cap - 1) { snprintf(err, err_cap, "command line too long"); return -1; }
        argv[argc++] = src + tpos;
        int done_tok = 0;
        while (i < end && !done_tok) {
            char c = src[i];
            if (c == ' ' || c == '\t') { i++; done_tok = 1; break; }
            if (c == '\n' || c == '\r') { snprintf(err, err_cap, "multiple-line scripts are not supported on this device"); return -1; }
            if (c == '\'' || c == '"') {
                char q = c;
                i++;
                int qclosed = 0;
                while (i < end) {
                    char qc = src[i++];
                    if (qc == q) { qclosed = 1; break; }
                    if (q == '"' && qc == '\\') {
                        if (i >= end) { snprintf(err, err_cap, "trailing escape"); return -1; }
                        char esc = src[i++];
                        if (esc == 'n') qc = '\n';
                        else if (esc == 't') qc = '\t';
                        else if (esc == 'r') qc = '\r';
                        else qc = esc;
                    }
                    if (tpos + 1 >= src_cap) { snprintf(err, err_cap, "command line too long"); return -1; }
                    src[tpos++] = qc;
                }
                if (!qclosed) { snprintf(err, err_cap, "unterminated quote"); return -1; }
                continue;
            }
            if (c == '|' || c == ';' || c == '>' || c == '<' || c == '`' || c == '&') {
                snprintf(err, err_cap, "shell operators (pipes/redirection/chaining/background) are not supported on this device");
                return -1;
            }
            if (c == '$' && i + 1 < end && src[i + 1] == '(') {
                snprintf(err, err_cap, "command substitution is not supported on this device");
                return -1;
            }
            if (tpos + 1 >= src_cap) { snprintf(err, err_cap, "command line too long"); return -1; }
            src[tpos++] = c;
            i++;
        }
        if (tpos + 1 > src_cap) { snprintf(err, err_cap, "command line too long"); return -1; }
        src[tpos++] = '\0';
    }
    *out_argc = argc;
    return 1;
}

void aic_dispatch_exec(aic_dispatcher_t *d, const char *script,
                       const char *request_id, const char *origin,
                       const char *stdin_data, size_t stdin_len,
                       int grant_approved,
                       bool (*is_cancelled)(void *), void *cancel_ctx,
                       char *out_buf, size_t out_cap,
                       aic_exec_outcome_t *out) {
    memset(out, 0, sizeof(*out));
    out->out_buf = out_buf;
    if (out_buf && out_cap) out_buf[0] = '\0';
    if (!d || !script) { set_fault(out, "invalid_argument", "exec script is required"); return; }
    if (out_cap < 2) { set_fault(out, "invalid_argument", "exec output buffer too small"); return; }

    size_t slen = strlen(script);
    if (slen >= AIC_MAX_CMD_LINE) { set_fault(out, "invalid_argument", "script exceeds embedded limit"); return; }
    char *tbuf = (char *)malloc(slen + 2);
    if (!tbuf) { set_fault(out, "overloaded", "out of memory to parse script"); return; }
    memcpy(tbuf, script, slen + 1);

    const char *argv[AIC_MAX_CMD_ARGS];
    int argc = 0;
    char terr[200];
    if (tokenize(tbuf, slen + 2, argv, &argc, terr, sizeof(terr)) < 0 || argc == 0) {
        free(tbuf);
        set_fault(out, "unsupported", terr[0] ? terr : "unsupported script syntax");
        return;
    }
    const char *cmd_name = argv[0];
    const aic_cmd_entry_t *entry = find_cmd(d, cmd_name);
    if (!entry) {
        char msg[180];
        snprintf(msg, sizeof(msg), "command '%s' is not registered on this device; run `commands` to list available commands", cmd_name);
        free(tbuf);
        set_fault(out, "unsupported", msg);
        return;
    }

    aic_cmd_ctx_t ctx;
    memset(&ctx, 0, sizeof(ctx));
    ctx.argc = argc;
    for (int i = 0; i < argc; i++) ctx.argv[i] = argv[i];
    ctx.request_id = request_id;
    ctx.origin = origin;
    ctx.stdin_data = stdin_data;
    ctx.stdin_len = stdin_len;
    ctx.grant_approved = grant_approved;
    ctx.user = entry->user ? entry->user : (void *)d;
    ctx.is_cancelled = is_cancelled;
    ctx.cancel_ctx = cancel_ctx;
    ctx._out_buf = out_buf;
    ctx._out_cap = out_cap - 1;
    ctx._out_len = 0;
    ctx._out_truncated = 0;

    int exit_code = 0;
    int is_help = 0;
    for (int i = 1; i < argc; i++) {
        if (strcmp(argv[i], "--help") == 0 || strcmp(argv[i], "-h") == 0) { is_help = 1; break; }
    }
    if (is_help) {
        aic_cmd_printf(&ctx, "%s - %s\n", entry->name, entry->help ? entry->help : "");
    } else if (d->allow && !d->allow(entry->name, d->allow_user)) {
        free(tbuf);
        set_fault(out, "permission_denied", "command denied by device local policy");
        return;
    } else {
        exit_code = entry->run(&ctx);
    }

    /* Strip internal token pointers before freeing tbuf: argv in ctx points into tbuf, so run() is already done. */
    free(tbuf);
    out->is_fault = 0;
    out->exit_code = exit_code;
    out->truncated = ctx._out_truncated;
    out->out_len = ctx._out_len;
}
