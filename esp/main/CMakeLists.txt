idf_component_register(
    SRCS "app_main.c" "ui.c" "audio_io.c" "agent_avatar.c" "lv_font_cjk_14.c" "lv_font_cjk_16.c"
    INCLUDE_DIRS "."
    REQUIRES nvs_flash esp_wifi esp_event esp_netif console esp_timer esp_app_format spi_flash esp_http_client
             esp_lvgl_adapter smartring_plus espressif__esp_codec_dev
             aic_client aic_realtime aic_core aic_nearby webp_dec
)
