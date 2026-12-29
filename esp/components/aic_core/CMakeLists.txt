idf_component_register(
    SRCS
        "src/aic_base64.c"
        "src/aic_sha256.c"
        "src/aic_json.c"
        "src/aic_creds.c"
        "src/aic_protocol.c"
        "src/aic_dispatch.c"
        "src/aic_nats_wire.c"
        "src/aic_realtime_proto.c"
        "src/aic_nearby.c"
    INCLUDE_DIRS "include"
)
