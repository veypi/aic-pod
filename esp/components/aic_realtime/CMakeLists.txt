idf_component_register(
    SRCS "src/aic_realtime.c"
    INCLUDE_DIRS "include"
    REQUIRES aic_core espressif__esp_websocket_client esp_http_client esp-tls mbedtls esp_timer heap
)
