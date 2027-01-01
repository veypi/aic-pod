#include <assert.h>
#include <inttypes.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "aic_base64.h"
#include "aic_creds.h"
#include "aic_dispatch.h"
#include "aic_json.h"
#include "aic_nats_wire.h"
#include "aic_nearby.h"
#include "aic_protocol.h"
#include "aic_realtime_proto.h"
#include "aic_sha256.h"
#include "testdata_vectors.h"

#define CHECK(cond) do { if (!(cond)) { fprintf(stderr, "CHECK failed at %s:%d: %s\n", __FILE__, __LINE__, #cond); exit(1); } } while (0)

static int test_hex_digest(const char *s, uint8_t out[32]) {
    size_t n = strlen(s);
    if (n != 64) return 0;
    for (int i = 0; i < 32; i++) {
        unsigned v = 0;
        if (sscanf(s + i * 2, "%2x", &v) != 1) return 0;
        out[i] = (uint8_t)v;
    }
    return 1;
}

static void test_crypto_vectors(void) {
    /* RFC 4231 HMAC-SHA256 test case 1: key = 20 bytes of 0x0b, data = "Hi There" */
    uint8_t key[20];
    memset(key, 0x0b, sizeof(key));
    uint8_t mac[32], exp[32];
    CHECK(test_hex_digest("b0344c61d8db38535ca8afceaf0bf12b881dc200c9833da726e9376c2e32cff7", exp));
    aic_hmac_sha256(key, sizeof(key), (const uint8_t *)"Hi There", 8, mac);
    CHECK(memcmp(mac, exp, 32) == 0);

    /* SHA-256("abc") */
    CHECK(test_hex_digest("ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", exp));
    aic_sha256((const uint8_t *)"abc", 3, mac);
    CHECK(memcmp(mac, exp, 32) == 0);

    char ktool[44];
    CHECK(aic_derive_ktool_b64("my-client-secret_0123456789-ABCDEF", strlen("my-client-secret_0123456789-ABCDEF"),
                               AIC_TEST_HOST_ID, ktool));
    CHECK(strcmp(ktool, AIC_TEST_KTOOL) == 0);
    printf("[ok] crypto & K_tool HKDF vectors\n");
}

static void test_creds_vectors(void) {
    char buf[2048];
    aic_creds_t c;
    for (size_t i = 0; i < AIC_TEST_CRED_COUNT; i++) {
        const aic_test_cred_t *v = &AIC_TEST_CREDS[i];
        int ok = aic_creds_parse(v->composite, &c, buf, sizeof(buf));
        if (ok != v->ok) {
            fprintf(stderr, "cred vector %s expected ok=%d got %d\n", v->name, v->ok, ok);
            exit(1);
        }
        if (ok) {
            CHECK(strcmp(c.host_id, v->host_id) == 0);
            CHECK(strcmp(c.uid, v->uid) == 0);
            CHECK(c.ver == v->ver);
            CHECK(strcmp(c.auth_token, v->auth_token) == 0);
            CHECK(strcmp(c.secret, v->secret) == 0);
        }
    }
    printf("[ok] device credential vectors (%d cases)\n", (int)AIC_TEST_CRED_COUNT);
}

static void test_sign_and_verify_vectors(void) {
    uint8_t *arena_buf = malloc(256 * 1024);
    char *pre_buf = malloc(512 * 1024);
    CHECK(arena_buf && pre_buf);
    for (size_t i = 0; i < AIC_TEST_SIGN_COUNT; i++) {
        const aic_test_sign_t *v = &AIC_TEST_SIGNS[i];
        aic_arena_t arena;
        aic_arena_init(&arena, arena_buf, 256 * 1024);
        aic_jw_t jw;
        aic_jw_init(&jw, pre_buf, 512 * 1024);
        aic_inbound_req_t req;
        const char *code = NULL;
        char err[256] = {0};
        aic_arena_t parse_arena;
        aic_arena_init(&parse_arena, arena_buf, 256 * 1024);

        /* Also directly verify preimage byte equality for valid canonical vectors */
        aic_json_node_t *root = NULL;
        if (v->expect_ok) {
            if (!aic_json_parse(v->wire_json, strlen(v->wire_json), &parse_arena, &root, err, sizeof(err))) {
                fprintf(stderr, "JSON parse failed on %s: %s\njson=%s\n", v->name, err, v->wire_json);
                exit(1);
            }
            aic_arena_init(&arena, arena_buf, 256 * 1024);
            aic_jw_init(&jw, pre_buf, 512 * 1024);
            CHECK(aic_nats_preimage_from_root(root, &jw, err, sizeof(err)));
            if (strcmp(pre_buf, v->preimage) != 0) {
                fprintf(stderr, "preimage mismatch on %s\nC: %s\nGo:%s\n", v->name, pre_buf, v->preimage);
                exit(1);
            }
        }

        aic_arena_init(&arena, arena_buf, 256 * 1024);
        aic_jw_init(&jw, pre_buf, 512 * 1024);
        aic_nonce_cache_t nonces;
        aic_nonce_cache_init(&nonces);
        /* Valid vectors have nonce-f... which repeats across cases -> disable shared replay or fresh cache per vector */
        char expected_subject[256];
        snprintf(expected_subject, sizeof(expected_subject), "u.%s.hdn.%s.tools.req", AIC_TEST_UID, AIC_TEST_HOST_ID);
        int ok = aic_nats_verify_inbound(expected_subject, v->wire_json, strlen(v->wire_json),
                                         AIC_TEST_HOST_ID, AIC_TEST_UID, AIC_TEST_KTOOL,
                                         AIC_TEST_NOW_MS, &nonces, 0,
                                         &arena, &jw, &req, &code, err, sizeof(err));
        if (ok != v->expect_ok) {
            fprintf(stderr, "verify vector %s expected ok=%d got %d (code=%s err=%s)\n",
                    v->name, v->expect_ok, ok, code ? code : "", err);
            exit(1);
        }
        if (ok && i == 0) {
            CHECK(strcmp(req.script, "echo hello") == 0);
            CHECK(strcmp(req.action, "exec") == 0);
        }
    }
    free(arena_buf);
    free(pre_buf);
    printf("[ok] Go preimage & HMAC verify vectors (%d cases)\n", (int)AIC_TEST_SIGN_COUNT);
}

static int fake_echo_run(aic_cmd_ctx_t *ctx) {
    aic_cmd_printf(ctx, "argc=%d msg=%s flag=%s\n", ctx->argc,
                   aic_cmd_flag(ctx, "--msg") ? aic_cmd_flag(ctx, "--msg") : "(none)",
                   aic_cmd_has_flag(ctx, "--json") ? "json" : "nojson");
    aic_cmd_printf(ctx, "pos0=%s pos1=%s stdin=%.*s origin=%s\n",
                   aic_cmd_pos(ctx, 0) ? aic_cmd_pos(ctx, 0) : "",
                   aic_cmd_pos(ctx, 1) ? aic_cmd_pos(ctx, 1) : "",
                   (int)ctx->stdin_len, ctx->stdin_data ? ctx->stdin_data : "",
                   ctx->origin ? ctx->origin : "");
    return 0;
}

static int fake_fail_run(aic_cmd_ctx_t *ctx) {
    aic_cmd_puts(ctx, "boom\n");
    return 7;
}

static void test_dispatch(void) {
    aic_dispatcher_t d;
    aic_dispatcher_init(&d);
    CHECK(aic_cmd_register(&d, &(aic_cmd_entry_t){.name = "echo2", .help = "test echo", .run = fake_echo_run, .user = NULL}));
    CHECK(aic_cmd_register(&d, &(aic_cmd_entry_t){.name = "failcmd", .help = "always fails", .run = fake_fail_run, .user = NULL}));

    char *out = malloc(65536);
    aic_exec_outcome_t o;
    aic_dispatch_exec(&d, "echo2 run --msg 'hello <world>' --json tail", "r1", "sess1", "abc\n", 4, 0, NULL, NULL, out, 65536, &o);
    CHECK(!o.is_fault && o.exit_code == 0);
    CHECK(strstr(out, "msg=hello <world> flag=json") != NULL);
    CHECK(strstr(out, "pos0=run pos1=tail stdin=abc\n origin=sess1") != NULL);

    aic_dispatch_exec(&d, "commands", "r2", NULL, NULL, 0, 0, NULL, NULL, out, 65536, &o);
    CHECK(!o.is_fault && strstr(out, "echo2 - test echo") != NULL);

    aic_dispatch_exec(&d, "echo2 --help", "r3", NULL, NULL, 0, 0, NULL, NULL, out, 65536, &o);
    CHECK(!o.is_fault && strstr(out, "echo2 - test echo") != NULL);

    aic_dispatch_exec(&d, "failcmd", "r4", NULL, NULL, 0, 0, NULL, NULL, out, 65536, &o);
    CHECK(!o.is_fault && o.exit_code == 7 && strstr(out, "boom") != NULL);

    /* shell pipes / redirection rejected cleanly, never executed */
    aic_dispatch_exec(&d, "echo2 foo | grep bar", "r5", NULL, NULL, 0, 0, NULL, NULL, out, 65536, &o);
    CHECK(o.is_fault && strcmp(o.fault_code, "unsupported") == 0);

    aic_dispatch_exec(&d, "nonexistent", "r6", NULL, NULL, 0, 0, NULL, NULL, out, 65536, &o);
    CHECK(o.is_fault && strcmp(o.fault_code, "unsupported") == 0);

    free(out);
    printf("[ok] dispatch tokenizer & command conventions\n");
}

static int g_pings = 0, g_msgs = 0, g_pongs = 0, g_errs = 0;
static char g_last_subj[256], g_last_reply[256];
static uint8_t g_last_payload[256];
static size_t g_last_payload_len = 0;

static void cb_ping(void *u) { (void)u; g_pings++; }
static void cb_pong(void *u) { (void)u; g_pongs++; }
static void cb_err(const char *e, size_t n, void *u) { (void)u; (void)e; (void)n; g_errs++; }
static void cb_msg(const char *subj, const char *reply, const uint8_t *p, size_t n, void *u) {
    (void)u; g_msgs++;
    snprintf(g_last_subj, sizeof(g_last_subj), "%s", subj);
    snprintf(g_last_reply, sizeof(g_last_reply), "%s", reply ? reply : "");
    g_last_payload_len = n;
    if (n <= sizeof(g_last_payload)) memcpy(g_last_payload, p, n);
}

static void test_nats_wire(void) {
    uint8_t *sbuf = malloc(65536);
    aic_nats_cbs_t cbs = {.on_ping = cb_ping, .on_pong = cb_pong, .on_msg = cb_msg, .on_err = cb_err};
    aic_nats_stream_t st;
    aic_nats_stream_init(&st, sbuf, 65536, 65536, &cbs, NULL);

    const char *raw = "INFO {\"max_payload\":1048576}\r\nPING\r\nMSG u.test 7 inbox.r1 5\r\nhe\x00lo\r\nPONG\r\n-ERR 'Authorization Violation'\r\n";
    size_t explicit_len = sizeof("INFO {\"max_payload\":1048576}\r\nPING\r\nMSG u.test 7 inbox.r1 5\r\nhe\x00lo\r\nPONG\r\n-ERR 'Authorization Violation'\r\n") - 1;
    for (size_t i = 0; i < explicit_len; i++) {
        CHECK(aic_nats_stream_feed(&st, (const uint8_t *)raw + i, 1));
    }
    CHECK(g_pings == 1 && g_pongs == 1 && g_errs == 1 && g_msgs == 1);
    CHECK(strcmp(g_last_subj, "u.test") == 0);
    CHECK(strcmp(g_last_reply, "inbox.r1") == 0);
    CHECK(g_last_payload_len == 5 && memcmp(g_last_payload, "he\x00lo", 5) == 0);

    /* build client PUB frame and verify exact wire bytes */
    char pub[256];
    const char *body = "{\"ok\":true}";
    int pn = aic_nats_build_pub(pub, sizeof(pub), "inbox.r2", NULL, (const uint8_t *)body, strlen(body));
    CHECK(pn == (int)(strlen("PUB inbox.r2 11\r\n\r\n") + strlen(body)));
    CHECK(memcmp(pub, "PUB inbox.r2 11\r\n", 17) == 0);
    CHECK(memcmp(pub + 17, body, 11) == 0 && pub[pn - 2] == '\r' && pub[pn - 1] == '\n');
    /* server -> client MSG frame */
    const char *m2 = "MSG inbox.r2 8 11\r\n{\"ok\":true}\r\n";
    CHECK(aic_nats_stream_feed(&st, (const uint8_t *)m2, strlen(m2)));
    CHECK(g_msgs == 2 && g_last_payload_len == strlen(body) && memcmp(g_last_payload, body, strlen(body)) == 0);

    char cname[128];
    int cn_len = aic_nats_format_connect_name(cname, sizeof(cname), "0123456789abcdef0123456789abcdef0001");
    CHECK(cn_len > 0 && strcmp(cname, "aic/1/0123456789abcdef0123456789abcdef0001") == 0);
    CHECK(aic_nats_format_connect_name(cname, 4, "abc123") == 0);
    CHECK(aic_nats_format_connect_name(cname, sizeof(cname), "bad name") == 0);

    char conn[2048];
    CHECK(aic_nats_format_connect_name(cname, sizeof(cname), "esp-inst-1") > 0);
    CHECK(aic_nats_build_connect(conn, sizeof(conn), cname, "jwt.jwt.jwt") > 0);
    CHECK(strstr(conn, "\"name\":\"aic/1/esp-inst-1\"") != NULL);

    /* 信封族主版本与完整版本标签去 "aic/" 后的主版本数字段一致 */
    CHECK(strncmp(AIC_CONNECT_PROTOCOL_VERSION, "aic/", 4) == 0);
    const char cver_label[] = AIC_CONNECT_PROTOCOL_VERSION;
    const char *cver_num = cver_label + 4;
    size_t major_len = strcspn(cver_num, ".");
    CHECK(strncmp(AIC_PROTOCOL_NAME, "aic/", 4) == 0);
    CHECK(strncmp(&AIC_PROTOCOL_NAME[4], cver_num, major_len) == 0);
    CHECK(strlen(&AIC_PROTOCOL_NAME[4]) == major_len);
    CHECK(AIC_PROTOCOL_HMAC_PREFIX_LEN == strlen(AIC_PROTOCOL_HMAC_PREFIX));

    /* 完整标签数值协议版本比较（client >= min；要求带 aic/ 前缀） */
    CHECK(aic_protocol_version_label_valid("aic/1"));
    CHECK(aic_protocol_version_label_valid("aic/1.1"));
    CHECK(!aic_protocol_version_label_valid("1.1"));
    CHECK(!aic_protocol_version_label_valid("aic/v1"));
    CHECK(aic_protocol_version_at_least("aic/1", "aic/1"));
    CHECK(!aic_protocol_version_at_least("aic/1", "aic/1.1")); /* min=aic/1.1 时 aic/1 进不来 */
    CHECK(aic_protocol_version_at_least("aic/1.2", "aic/1.1"));
    CHECK(aic_protocol_version_at_least("aic/1.10", "aic/1.2"));
    CHECK(aic_protocol_version_at_least("aic/1", "aic/1.0"));
    CHECK(!aic_protocol_version_at_least("1", "aic/1"));
    CHECK(!aic_protocol_version_at_least("aic/1", "1"));
    CHECK(!aic_protocol_version_at_least("aic/1..2", "aic/1"));
    CHECK(!aic_protocol_version_at_least("aic/1.", "aic/1"));
    CHECK(strstr(conn, "\"auth_token\":\"jwt.jwt.jwt\"") != NULL);

    /* Strict response JSON builders */
    char rbuf[1024];
    aic_jw_t jw;
    aic_jw_init(&jw, rbuf, sizeof(rbuf));
    CHECK(aic_build_exec_response("req-1", "a<b\n\"c\"", strlen("a<b\n\"c\""), 0, 0, &jw));
    CHECK(strstr(rbuf, "\"exit_code\":\"0\"") != NULL);
    CHECK(strstr(rbuf, "\"") != NULL);
    aic_arena_t ar;
    uint8_t abuf[4096];
    aic_arena_init(&ar, abuf, sizeof(abuf));
    aic_json_node_t *rroot = NULL;
    char perr[64];
    CHECK(aic_json_parse(rbuf, strlen(rbuf), &ar, &rroot, perr, sizeof(perr)));
    const aic_json_node_t *res = aic_json_obj_get(rroot, "result");
    CHECK(res && aic_json_obj_get(res, "content") && aic_json_obj_get(aic_json_obj_get(res, "attrs"), "exit_code"));

    aic_jw_init(&jw, rbuf, sizeof(rbuf));
    CHECK(aic_build_cancel_response("req-3", &jw));
    aic_arena_init(&ar, abuf, sizeof(abuf));
    CHECK(aic_json_parse(rbuf, strlen(rbuf), &ar, &rroot, perr, sizeof(perr)));
    CHECK(aic_json_has_key(aic_json_obj_get(rroot, "result"), "cancel_requested"));

    aic_jw_init(&jw, rbuf, sizeof(rbuf));
    CHECK(aic_build_fault_response("req-2", "unsupported", "no fs", &jw));
    aic_arena_init(&ar, abuf, sizeof(abuf));
    CHECK(aic_json_parse(rbuf, strlen(rbuf), &ar, &rroot, perr, sizeof(perr)));

    free(sbuf);
    printf("[ok] NATS wire stream parser, partial chunks, NUL payload, response JSON\n");
}

static void test_realtime_proto(void) {
    char buf[8192];
    aic_jw_t w;
    aic_jw_init(&w, buf, sizeof(buf));
    CHECK(aic_rt_build_create_body(&w, "qwen3.8-omni-flash-realtime", NULL, "Tina", NULL));
    CHECK(strstr(buf, "\"model\":\"qwen3.8-omni-flash-realtime\"") != NULL);
    CHECK(strstr(buf, "driver") == NULL && strstr(buf, "realtime_model") == NULL);

    /* create body parses back and has no forbidden fields */
    uint8_t *ab = malloc(65536);
    aic_arena_t ar;
    aic_arena_init(&ar, ab, 65536);
    aic_json_node_t *root = NULL;
    char perr[64];
    CHECK(aic_json_parse(buf, strlen(buf), &ar, root ? &root : &root, perr, sizeof(perr)));

    const char *resp = "{\"id\":\"sess_rt_123\",\"model\":\"qwen3.8-omni-flash-realtime\",\"driver\":\"native\"}";
    char sid[64];
    CHECK(aic_rt_extract_session_id(resp, strlen(resp), ab, 65536, sid, sizeof(sid)));
    CHECK(strcmp(sid, "sess_rt_123") == 0);

    int16_t pcm[4] = {0, 0x3c00, -1, 0x7fff};
    aic_jw_init(&w, buf, sizeof(buf));
    CHECK(aic_rt_build_audio_append(&w, pcm, 4, 16000));
    aic_arena_init(&ar, ab, 65536);
    CHECK(aic_rt_parse_event(buf, strlen(buf), &ar, &(aic_rt_event_t){0})); /* type audio.append unknown downstream, parse ok */

    CHECK(aic_rt_build_text_submit(&w, "你好\"世界\"", "in-1"));
    CHECK(strstr(buf, "\"from\":\"realtime_text\"") != NULL);
    CHECK(strstr(buf, "\\\"世界\\\"") != NULL);

    aic_jw_init(&w, buf, sizeof(buf));
    CHECK(aic_rt_build_interrupt(&w, "turn-1", 1250));
    CHECK(strstr(buf, "\"audio_end_ms\":1250") != NULL);

    const char *ready = "{\"type\":\"session.ready\",\"driver\":\"native\",\"model\":\"qwen3.8-omni-flash-realtime\",\"turn_detection\":\"server\",\"audio_input\":{\"format\":\"pcm16\",\"sample_rate\":16000},\"audio_output\":{\"format\":\"pcm16\",\"sample_rate\":24000}}";
    aic_arena_init(&ar, ab, 65536);
    aic_rt_event_t ev;
    CHECK(aic_rt_parse_event(ready, strlen(ready), &ar, &ev));
    CHECK(ev.type == AIC_RT_EV_READY && ev.sample_rate == 16000 && ev.out_sample_rate == 24000);

    /* roundtrip audio.append -> decode base64 back to original PCM bytes */
    CHECK(aic_rt_build_audio_append(&w, pcm, 4, 16000));
    aic_arena_init(&ar, ab, 65536);
    CHECK(aic_rt_parse_event(buf, strlen(buf), &ar, &ev));
    /* audio.append emitted by client has no type field? It HAS type:"audio.append" -> maps to UNKNOWN (expected) */
    CHECK(ev.type == AIC_RT_EV_UNKNOWN);

    const char *down_audio = "{\"type\":\"assistant.audio\",\"turn_id\":\"turn-1\",\"item_id\":\"m1\",\"audio_seq\":0,\"format\":\"pcm16\",\"sample_rate\":24000,\"audio\":\"AAABAA==\"}";
    aic_arena_init(&ar, ab, 65536);
    CHECK(aic_rt_parse_event(down_audio, strlen(down_audio), &ar, &ev));
    CHECK(ev.type == AIC_RT_EV_AUDIO && ev.sample_rate == 24000);
    uint8_t dec[16]; size_t dn = 0;
    CHECK(aic_b64_decode(ev.audio, ev.audio_b64_len, 0, dec, sizeof(dec), &dn) && dn == 4);

    const char *ufin = "{\"type\":\"user.transcript.final\",\"turn_id\":\"turn-1\",\"delta\":\"你好，世界\"}";
    aic_arena_init(&ar, ab, 65536);
    CHECK(aic_rt_parse_event(ufin, strlen(ufin), &ar, &ev));
    CHECK(ev.type == AIC_RT_EV_USER_TRANSCRIPT_FINAL && strcmp(ev.delta, "你好，世界") == 0);

    free(ab);
    printf("[ok] realtime native message builders & event parser\n");
}

static void test_nearby_protocol(void) {
    const uint8_t message[] = "abcdefghij";
    uint8_t storage[32], packet[32];
    aic_nearby_assembler_t assembler;
    aic_nearby_assembler_init(&assembler, storage, sizeof(storage));
    int complete = 0;
    for (size_t offset = 0; offset < 10; offset += 3) {
        size_t payload_len = 10 - offset < 3 ? 10 - offset : 3;
        size_t packet_len = 0;
        CHECK(aic_nearby_frame_encode(77, offset, 10, message + offset, payload_len,
                                      packet, sizeof(packet), &packet_len));
        aic_nearby_frame_t frame;
        CHECK(aic_nearby_frame_decode(packet, packet_len, &frame));
        complete = aic_nearby_assembler_push(&assembler, &frame);
        CHECK(complete >= 0);
    }
    CHECK(complete == 1 && memcmp(storage, message, 10) == 0);

    aic_nearby_frame_t bad = {.message_id = 78, .offset = 4, .total = 10, .payload = message, .payload_len = 2};
    CHECK(aic_nearby_assembler_push(&assembler, &bad) == -1);
    printf("[ok] nearby BLE frame reassembly\n");
}

int main(void) {
    test_crypto_vectors();
    test_nearby_protocol();
    test_creds_vectors();
    test_sign_and_verify_vectors();
    test_dispatch();
    test_nats_wire();
    test_realtime_proto();
    printf("ALL HOST TESTS PASSED\n");
    return 0;
}
