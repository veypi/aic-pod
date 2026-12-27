#pragma once

#include <stdbool.h>
#include <stdint.h>
#include "esp_err.h"
#include "aic_realtime.h"

#ifdef __cplusplus
extern "C" {
#endif

/* Initialize BSP ES8311 audio + I2S (must run after bsp_display_init so I2C bus exists). */
esp_err_t audio_io_init(void);

/* Start mic & speaker FreeRTOS tasks attached to the given aic_realtime handle. Idempotent. */
esp_err_t audio_io_start(aic_realtime_handle_t rt);

void audio_io_set_volume(int percent);
int audio_io_get_volume(void);

uint64_t audio_io_speaker_samples_played(void);
uint64_t audio_io_mic_samples_sent(void);
bool audio_io_speaker_active(void);

#ifdef __cplusplus
}
#endif
