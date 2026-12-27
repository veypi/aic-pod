#include "audio_io.h"

#include <string.h>

#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "freertos/idf_additions.h"
#include "esp_log.h"
#include "esp_timer.h"
#include "esp_heap_caps.h"
#include "esp_codec_dev.h"
#include "bsp/smartring_plus.h"
#include "ui.h"

static const char *TAG = "audio_io";

#define I2S_FS 48000
#define MIC_BLK_FRAMES 2880            /* 60 ms stereo frames at 48k */
#define MIC_OUT_MAX 2048
#define SPK_PULL_MAX 2048              /* mono input samples per pull block */
#define SPK_OUT_MAX_FRAMES 8192        /* resampled 48k stereo output capacity (frames) */

static aic_realtime_handle_t s_rt;
static volatile bool s_running;
static volatile uint64_t s_spk_samples;
static volatile uint64_t s_mic_samples;
static volatile bool s_spk_active;
static volatile int64_t s_spk_last_off_ms; /* mono ms when speaker last muted after playback */
static volatile int s_vol_percent = 75;
static volatile int s_mic_lvl = 0;
static volatile int s_spk_lvl = 0;

static int pcm_level_pct(const int16_t *p, size_t n) {
    if (!p || n == 0) return 0;
    uint64_t sum = 0;
    for (size_t i = 0; i < n; i++) {
        int v = p[i];
        sum += (uint32_t)(v < 0 ? -v : v);
    }
    uint32_t avg = (uint32_t)(sum / n);
    int pct = (int)(avg / 22); /* typical speech mean-abs ~300..2200 -> 14..100 */
    if (pct > 100) pct = 100;
    return pct;
}

/* Half-duplex echo gate (no AEC reference): upload mic only when speaker has been idle
 * (unmuted/draining + acoustic reverb tail) for at least this long. */
#define ECHO_TAIL_MS 900

static int16_t *s_mic_stereo;   /* MIC_BLK_FRAMES * 2 int16 */
static int16_t *s_mic_mono;     /* MIC_OUT_MAX int16 */
static int16_t *s_spk_out;      /* SPK_OUT_MAX_FRAMES * 2 int16 */

static void *xm(size_t n) {
    void *p = heap_caps_malloc(n, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT);
    if (!p) p = heap_caps_malloc(n, MALLOC_CAP_8BIT);
    return p;
}

void audio_io_set_volume(int percent) {
    if (percent < 0) percent = 0;
    if (percent > 100) percent = 100;
    s_vol_percent = percent;
    esp_codec_dev_handle_t codec = bsp_audio_get_codec();
    if (codec) esp_codec_dev_set_out_vol(codec, (uint8_t)percent);
}

int audio_io_get_volume(void) { return s_vol_percent; }

esp_err_t audio_io_init(void) {
    esp_err_t err = bsp_audio_init();
    if (err != ESP_OK) return err;
    esp_codec_dev_handle_t codec = bsp_audio_get_codec();
    if (!codec) return ESP_ERR_INVALID_STATE;
    esp_codec_dev_set_out_vol(codec, (uint8_t)s_vol_percent);
    esp_codec_dev_set_in_gain(codec, 30.0f); /* 30 dB default mic gain (6 dB steps in driver) */
    bsp_audio_set_mute(true);

    s_mic_stereo = (int16_t *)xm((size_t)MIC_BLK_FRAMES * 2 * sizeof(int16_t));
    s_mic_mono = (int16_t *)xm((size_t)MIC_OUT_MAX * sizeof(int16_t));
    s_spk_out = (int16_t *)xm((size_t)SPK_OUT_MAX_FRAMES * 2 * sizeof(int16_t));
    if (!s_mic_stereo || !s_mic_mono || !s_spk_out) return ESP_ERR_NO_MEM;
    return ESP_OK;
}

static void mic_task(void *arg) {
    (void)arg;
    const size_t bytes_needed = (size_t)MIC_BLK_FRAMES * 2 * sizeof(int16_t);
    while (s_running) {
        esp_err_t err = bsp_audio_read(s_mic_stereo, bytes_needed, 200);
        if (err != ESP_OK) continue;
        if (!s_rt || aic_realtime_state(s_rt) != AIC_RT_STATE_ONLINE || aic_realtime_is_mic_muted(s_rt)) {
            continue;
        }
        /* Keep draining I2S RX above, but drop mic blocks while speaker is sounding or reverb tail active
         * so server_vad never hears our own TTS output. */
        int64_t now_ms = esp_timer_get_time() / 1000LL;
        if (s_spk_active || now_ms - s_spk_last_off_ms < ECHO_TAIL_MS) {
            s_mic_lvl = 0;
            ui_set_audio_levels(0, s_spk_lvl);
            continue;
        }
        int target_rate = aic_realtime_input_sample_rate(s_rt);
        if (target_rate <= 0) target_rate = 16000;
        int step = I2S_FS / target_rate; /* 48k/16k=3, 48k/24k=2 exact integer box average */
        if (step < 1) step = 1;
        if (MIC_BLK_FRAMES % step != 0) step = 1;

        size_t out_n = (size_t)(MIC_BLK_FRAMES / step);
        if (out_n > MIC_OUT_MAX) out_n = MIC_OUT_MAX;
        for (size_t k = 0; k < out_n; k++) {
            int32_t sum = 0;
            for (int j = 0; j < step; j++) {
                size_t fi = (k * step + j) * 2;
                sum += ((int32_t)s_mic_stereo[fi] + s_mic_stereo[fi + 1]) / 2;
            }
            s_mic_mono[k] = (int16_t)(sum / step);
        }
        if (aic_realtime_push_mic_pcm(s_rt, s_mic_mono, out_n)) {
            s_mic_samples += out_n;
            s_mic_lvl = pcm_level_pct(s_mic_mono, out_n);
            ui_set_audio_levels(s_mic_lvl, s_spk_lvl);
        }
    }
    vTaskDelete(NULL);
}

/* Linear streaming resampler state: next output sample sits between previous left sample
 * (carry_s when local index == -1) and in[i] at fraction phase_q16. */
typedef struct {
    int16_t carry_s;
    uint32_t phase_q16;
} lin_rs_t;

static size_t resample_to_48k_stereo(lin_rs_t *rs, const int16_t *in, size_t n_in, int src_rate,
                                     int16_t *out_stereo, size_t max_out_frames) {
    if (n_in == 0 || src_rate <= 0 || src_rate > I2S_FS) return 0;
    uint32_t step_q16 = (uint32_t)(((uint64_t)src_rate * 65536ULL) / I2S_FS); /* <= 1.0 in Q16 */
    if (step_q16 == 0) step_q16 = 1;
    size_t out_frames = 0;
    size_t i = 0;

    while (i < n_in && out_frames < max_out_frames) {
        int16_t s0 = (i == 0) ? rs->carry_s : in[i - 1];
        int16_t s1 = in[i];
        uint32_t frac = rs->phase_q16 & 0xFFFFu;
        int32_t v = (int32_t)s0 + (int32_t)(((int32_t)(s1 - s0) * (int32_t)frac) >> 16);
        out_stereo[out_frames * 2] = (int16_t)v;
        out_stereo[out_frames * 2 + 1] = (int16_t)v;
        out_frames++;
        uint64_t ph = (uint64_t)rs->phase_q16 + step_q16;
        if (ph >= 65536ULL) {
            size_t adv = (size_t)(ph >> 16);
            rs->phase_q16 = (uint32_t)(ph & 0xFFFFULL);
            i += adv;
        } else {
            rs->phase_q16 = (uint32_t)ph;
        }
    }
    rs->carry_s = in[n_in - 1];
    return out_frames;
}

static void speaker_task(void *arg) {
    (void)arg;
    int16_t *pcm_in = (int16_t *)xm((size_t)SPK_PULL_MAX * sizeof(int16_t));
    if (!pcm_in) {
        vTaskDelete(NULL);
        return;
    }
    lin_rs_t rs = {.carry_s = 0, .phase_q16 = 0};
    int64_t last_write_ms = 0;
    bool unmuted = false;

    while (s_running) {
        int src_rate = aic_realtime_output_sample_rate(s_rt);
        size_t n = 0;
        if (s_rt) n = aic_realtime_read_audio_pcm(s_rt, pcm_in, SPK_PULL_MAX, &src_rate, 50);

        if (n > 0) {
            s_spk_lvl = pcm_level_pct(pcm_in, n);
            ui_set_audio_levels(s_mic_lvl, s_spk_lvl);
            size_t produced = resample_to_48k_stereo(&rs, pcm_in, n, src_rate, s_spk_out, SPK_OUT_MAX_FRAMES);
            if (produced > 0) {
                if (!unmuted) {
                    bsp_audio_set_mute(false);
                    unmuted = true;
                    s_spk_active = true;
                    ESP_LOGI(TAG, "speaker unmute at %lld", (long long)(esp_timer_get_time() / 1000LL));
                }
                bsp_audio_write(s_spk_out, produced * 2 * sizeof(int16_t));
                s_spk_samples += produced;
                last_write_ms = esp_timer_get_time() / 1000LL;
            }
        } else if (unmuted) {
            int64_t now = esp_timer_get_time() / 1000LL;
            if (now - last_write_ms > 200) {
                /* Turn tail drained: mute speaker to avoid pop/noise (per BSP timing rule). */
                bsp_audio_set_mute(true);
                unmuted = false;
                s_spk_last_off_ms = now;
                s_spk_active = false;
                s_spk_lvl = 0;
                ui_set_audio_levels(s_mic_lvl, 0);
                ESP_LOGI(TAG, "speaker mute at %lld (mic opens after %dms)", (long long)now, ECHO_TAIL_MS);
                rs.phase_q16 = 0;
            }
        }
    }
    bsp_audio_set_mute(true);
    vTaskDelete(NULL);
}

esp_err_t audio_io_start(aic_realtime_handle_t rt) {
    if (!s_mic_stereo || !s_spk_out) return ESP_ERR_INVALID_STATE;
    if (s_running) { s_rt = rt; return ESP_OK; }
    s_rt = rt;
    s_running = true;
    if (xTaskCreateWithCaps(mic_task, "aic_mic", 6144, NULL, 6, NULL, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) != pdPASS) return ESP_ERR_NO_MEM;
    if (xTaskCreateWithCaps(speaker_task, "aic_spk", 6144, NULL, 7, NULL, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) != pdPASS) return ESP_ERR_NO_MEM;
    ESP_LOGI(TAG, "audio tasks started (I2S 48k stereo <-> realtime PCM16)");
    return ESP_OK;
}

uint64_t audio_io_speaker_samples_played(void) { return s_spk_samples; }
uint64_t audio_io_mic_samples_sent(void) { return s_mic_samples; }
bool audio_io_speaker_active(void) { return s_spk_active; }
