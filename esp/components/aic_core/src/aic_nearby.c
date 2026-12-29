#include "aic_nearby.h"

#include <string.h>

static void put_be16(uint8_t *p, uint16_t v) {
    p[0] = (uint8_t)(v >> 8);
    p[1] = (uint8_t)v;
}

static uint16_t get_be16(const uint8_t *p) {
    return (uint16_t)((uint16_t)p[0] << 8 | p[1]);
}

int aic_nearby_frame_encode(uint16_t message_id, size_t offset, size_t total,
                            const uint8_t *payload, size_t payload_len,
                            uint8_t *out, size_t out_cap, size_t *out_len) {
    if (!out || !out_len || (!payload && payload_len) || total == 0 || total > AIC_NEARBY_MAX_MESSAGE ||
        offset >= total || payload_len > total - offset ||
        out_cap < AIC_NEARBY_FRAME_HEADER + payload_len) return 0;
    out[0] = 1;
    out[1] = 0;
    put_be16(out + 2, message_id);
    put_be16(out + 4, (uint16_t)offset);
    put_be16(out + 6, (uint16_t)total);
    if (payload_len) memcpy(out + AIC_NEARBY_FRAME_HEADER, payload, payload_len);
    *out_len = AIC_NEARBY_FRAME_HEADER + payload_len;
    return 1;
}

int aic_nearby_frame_decode(const uint8_t *packet, size_t packet_len,
                            aic_nearby_frame_t *out) {
    if (!packet || !out || packet_len < AIC_NEARBY_FRAME_HEADER || packet[0] != 1 || packet[1] != 0) return 0;
    size_t offset = get_be16(packet + 4);
    size_t total = get_be16(packet + 6);
    size_t payload_len = packet_len - AIC_NEARBY_FRAME_HEADER;
    if (total == 0 || offset >= total || payload_len > total - offset) return 0;
    out->message_id = get_be16(packet + 2);
    out->offset = offset;
    out->total = total;
    out->payload = packet + AIC_NEARBY_FRAME_HEADER;
    out->payload_len = payload_len;
    return 1;
}

void aic_nearby_assembler_init(aic_nearby_assembler_t *a, uint8_t *buffer, size_t buffer_cap) {
    if (!a) return;
    a->buffer = buffer;
    a->buffer_cap = buffer_cap;
    aic_nearby_assembler_reset(a);
}

void aic_nearby_assembler_reset(aic_nearby_assembler_t *a) {
    if (!a) return;
    a->message_id = 0;
    a->expected_offset = 0;
    a->total = 0;
}

int aic_nearby_assembler_push(aic_nearby_assembler_t *a, const aic_nearby_frame_t *frame) {
    if (!a || !frame || !a->buffer || frame->total > a->buffer_cap) return -1;
    if (frame->offset == 0) {
        aic_nearby_assembler_reset(a);
        a->message_id = frame->message_id;
        a->total = frame->total;
    }
    if (a->message_id != frame->message_id || a->expected_offset != frame->offset ||
        frame->payload_len > a->total - a->expected_offset) {
        aic_nearby_assembler_reset(a);
        return -1;
    }
    memcpy(a->buffer + a->expected_offset, frame->payload, frame->payload_len);
    a->expected_offset += frame->payload_len;
    if (a->expected_offset == a->total) return 1;
    return 0;
}
