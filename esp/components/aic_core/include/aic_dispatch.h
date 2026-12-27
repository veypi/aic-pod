#pragma once

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define AIC_MAX_CMD_ARGS 48
#define AIC_MAX_CMDS     48
#define AIC_MAX_CMD_LINE (64 * 1024)

typedef struct aic_cmd_ctx aic_cmd_ctx_t;

typedef struct {
    const char *name;          /* command name or service alias */
    const char *help;          /* shown by `<name> --help` and `commands info <name>` */
    int (*run)(aic_cmd_ctx_t *ctx); /* returns exit code (0 = ok); writes output via aic_cmd_printf/write */
    void *user;
} aic_cmd_entry_t;

struct aic_cmd_ctx {
    /* argv[0] is command name; positional/flag tokens all present */
    int argc;
    const char *argv[AIC_MAX_CMD_ARGS];
    const char *request_id;
    const char *origin;        /* session id (may be NULL) */
    const char *stdin_data;    /* ExecPayload.stdin (NULL if empty) */
    size_t stdin_len;
    int grant_approved;
    void *user;                /* entry user pointer (set per command) */
    bool (*is_cancelled)(void *cancel_ctx);
    void *cancel_ctx;

    /* internal output builder */
    char *_out_buf;
    size_t _out_cap;
    size_t _out_len;
    int _out_truncated;
};

typedef struct {
    aic_cmd_entry_t entries[AIC_MAX_CMDS];
    int count;
    /* Optional policy gate called before running any command (NULL = allow). */
    int (*allow)(const char *cmd_name, void *user);
    void *allow_user;
} aic_dispatcher_t;

void aic_dispatcher_init(aic_dispatcher_t *d);
int aic_cmd_register(aic_dispatcher_t *d, const aic_cmd_entry_t *entry);

void aic_cmd_write(aic_cmd_ctx_t *ctx, const char *data, size_t n);
void aic_cmd_puts(aic_cmd_ctx_t *ctx, const char *s);
void aic_cmd_printf(aic_cmd_ctx_t *ctx, const char *fmt, ...);
int aic_cmd_was_truncated(const aic_cmd_ctx_t *ctx);
bool aic_cmd_is_cancelled(const aic_cmd_ctx_t *ctx);

/* Helpers for `<cmd> <sub> --flag value` / `--key=value` style:
 * - aic_cmd_arg(ctx, n): nth positional (skipping argv[0] and `--flag value` pairs heuristically is error-prone;
 *   instead provide explicit flag lookup and positional accessor for tokens without a preceding value flag). */
const char *aic_cmd_flag(const aic_cmd_ctx_t *ctx, const char *flag); /* supports "--flag value" and "--flag=value"; returns NULL if absent or valueless */
int aic_cmd_has_flag(const aic_cmd_ctx_t *ctx, const char *flag);    /* true if flag token appears */
const char *aic_cmd_pos(const aic_cmd_ctx_t *ctx, int index);        /* index 0-based among non-flag tokens that aren't a --flag value */
int aic_cmd_pos_count(const aic_cmd_ctx_t *ctx);

/* Result of exec parsing/running — serialized into protocol Output or Fault by caller. */
typedef struct {
    int is_fault;                /* 1 => return protocol Fault(code, message), 0 => return Output */
    const char *fault_code;      /* points to static string */
    char fault_msg[256];
    int exit_code;
    int truncated;               /* 1 => attrs.truncated="true" */
    const char *out_buf;         /* content buffer (owned by caller-provided buffer) */
    size_t out_len;
} aic_exec_outcome_t;

/* Parse script as a single command invocation and run it.
 * out_buf is caller-owned buffer used for handler output.
 * Special shell operators (pipes, redirection, semicolons, multiple lines, backticks, $()) are rejected with
 * unsupported/invalid_argument Faults instead of being misinterpreted. */
void aic_dispatch_exec(aic_dispatcher_t *d, const char *script,
                       const char *request_id, const char *origin,
                       const char *stdin_data, size_t stdin_len,
                       int grant_approved,
                       bool (*is_cancelled)(void *), void *cancel_ctx,
                       char *out_buf, size_t out_cap,
                       aic_exec_outcome_t *out);

#ifdef __cplusplus
}
#endif
