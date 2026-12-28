#pragma once

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct {
    const char *server_origin;
    const char *credential;
    const char *parent_host_id;
    const char *wifi_ssid;
    const char *wifi_password;
} aic_nearby_apply_t;

/* Called on the internal-RAM nearby worker after unified ensure + hello/apply delivery. */
typedef int (*aic_nearby_apply_cb_t)(void *ctx, const aic_nearby_apply_t *configuration);

typedef struct {
    const char *device_name;
    const char *client_type;
    const char *client_os;
    aic_nearby_apply_cb_t on_apply;
    void *ctx;
} aic_nearby_config_t;

int aic_nearby_config_start(const aic_nearby_config_t *config);

typedef struct {
    int advertising;
    int connected;
    int notifying;
} aic_nearby_status_t;

const char *aic_nearby_config_device_uuid(void);
void aic_nearby_config_status(aic_nearby_status_t *status);

#ifdef __cplusplus
}
#endif
