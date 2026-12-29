idf_component_register(
    SRCS "src/aic_nearby_config.c"
    INCLUDE_DIRS "include"
    REQUIRES aic_core bt nvs_flash json esp_hw_support
)
