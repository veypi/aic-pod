#pragma once

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define AIC_NEARBY_PROTOCOL "hosts_nearby/1"
#define AIC_NEARBY_FRAME_HEADER 8
#define AIC_NEARBY_MAX_MESSAGE 65535

typedef struct {
    uint16_t message_id;
    size_t offset;
    size_t total;
    const uint8_t *payload;
    size_t payload_len;
} aic_nearby_frame_t;

int aic_nearby_frame_encode(uint16_t message_id, size_t offset, size_t total,
                            const uint8_t *payload, size_t payload_len,
                            uint8_t *out, size_t out_cap, size_t *out_len);
int aic_nearby_frame_decode(const uint8_t *packet, size_t packet_len,
                            aic_nearby_frame_t *out);

typedef struct {
    uint16_t message_id;
    size_t expected_offset;
    size_t total;
    uint8_t *buffer;
    size_t buffer_cap;
} aic_nearby_assembler_t;

void aic_nearby_assembler_init(aic_nearby_assembler_t *a, uint8_t *buffer, size_t buffer_cap);
void aic_nearby_assembler_reset(aic_nearby_assembler_t *a);
/* 1 = complete, 0 = need more frames, -1 = malformed/out-of-order/capacity error. */
int aic_nearby_assembler_push(aic_nearby_assembler_t *a, const aic_nearby_frame_t *frame);

#ifdef __cplusplus
}
#endif
