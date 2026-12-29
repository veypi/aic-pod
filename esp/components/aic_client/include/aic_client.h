#pragma once

#include <stdbool.h>
#include <stddef.h>

#include "esp_err.h"
#include "aic_dispatch.h"

#ifdef __cplusplus
extern "C" {
#endif

typedef enum {
    AIC_CLIENT_STOPPED = 0,
    AIC_CLIENT_SYNCING_CLOCK,
    AIC_CLIENT_CONNECTING,
    AIC_CLIENT_AUTHENTICATING,
    AIC_CLIENT_ONLINE,
    AIC_CLIENT_RECONNECTING,
    AIC_CLIENT_CREDENTIAL_INVALID,
    AIC_CLIENT_UPGRADE_REQUIRED,
} aic_client_state_t;

typedef struct aic_client *aic_client_handle_t;

typedef struct {
    const char *server_url;   /* e.g. "https://ivec-ai.com" or "http://192.168.1.10:4000/prefix" — copied by aic_client_init */
    const char *credential;   /* "<host_id>.<jwt>.<client_secret>" — copied by aic_client_init; caller persists it in NVS */
    const char *device_name;  /* hostname in caps (optional; defaults to "esp32-<last6 host_id>") */
    const char *device_type;  /* caps.device_type, defaults to "esp32" */
    const char *client_version;/* caps.client_version 自报展示版本，原样上报；默认 CONFIG_AIC_CLIENT_DEFAULT_VERSION */
    const char *cert_pem;     /* optional custom CA PEM; NULL = use esp_crt_bundle_attach bundle */
    void (*on_state)(aic_client_state_t state, const char *detail, void *user);
    void *on_state_user;
} aic_client_config_t;

esp_err_t aic_client_init(const aic_client_config_t *cfg, aic_client_handle_t *out);
esp_err_t aic_client_start(aic_client_handle_t h);
/* Request graceful stop (non-blocking); workers finish current command and exit. */
esp_err_t aic_client_stop(aic_client_handle_t h);
/* Stops and waits (up to 8s) for all tasks to exit before freeing. Safe to call once. */
esp_err_t aic_client_destroy(aic_client_handle_t h);

/* Register a device command / service alias before or after start (thread-safe).
 * Unregister via aic_client_unregister_cmd is not provided: keep table stable once published. */
esp_err_t aic_client_register_cmd(aic_client_handle_t h, const aic_cmd_entry_t *cmd);

aic_client_state_t aic_client_state(aic_client_handle_t h);
const char *aic_client_host_id(aic_client_handle_t h);
/* Current epoch time in ms synced from platform /api/time; returns 0 if not synced yet. */
int64_t aic_client_epoch_ms(aic_client_handle_t h);

/* Derive NATS WebSocket URL from server base URL (exposed for testing/reuse). */
int aic_client_derive_nats_url(const char *server_url, char *out, size_t out_cap);

#ifdef __cplusplus
}
#endif
