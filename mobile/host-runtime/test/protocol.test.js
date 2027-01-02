import test from "node:test";
import assert from "node:assert/strict";
import {
  parseDeviceCredential, natsVerify, natsRelayVerify, natsSign, decodeEnvelopeBytes, connectClientName, parseConnectProtocolVersion,
  protocolVersionAtLeast, isProtocolUpgradeRequired, isProtocolVersionLabel, TOOL_PROTOCOL, CONNECT_PROTOCOL_VERSION,
} from "../src/protocol.js";
import { deriveKTool } from "../src/crypto.js";

const KTOOL = "lmxaIVI5gvaf-gE8JIxAoisq_vjdKcMd8LZ8at6ImKo";
const HOST_ID = "0123456789abcdef0123456789abcdef0001";
const UID = "0123456789abcdef0123456789abcdef";
const R1 = JSON.parse('{"host_id":"0123456789abcdef0123456789abcdef0001","subject":"u.0123456789abcdef0123456789abcdef.hdn.0123456789abcdef0123456789abcdef0001.tools.req","caller":"0123456789abcdef0123456789abcdef","origin":"sess_1","authorization_until_ms":1767201800000,"nonce":"n_abc123","deadline_ms":1767200300000,"request":{"protocol":"aic/1","request_id":"r_1","action":"exec","exec":{"script":"return await phone.battery();","stdin":"abc","wait_ms":30000},"timeout_ms":35000},"signature":"KtRtznKHICOaSw380VzNk-VyAwhEfDNIZM07BQWVuzU"}');
const R2 = JSON.parse('{"host_id":"0123456789abcdef0123456789abcdef0001","subject":"u.0123456789abcdef0123456789abcdef.hdn.0123456789abcdef0123456789abcdef0001.tools.req","caller":"0123456789abcdef0123456789abcdef","origin":"sess_2","scope":"fs","authorization_until_ms":1767201800000,"nonce":"n_abc123","deadline_ms":1767200300000,"request":{"protocol":"aic/1","request_id":"r_2","action":"fs","fs":{"method":"text","action":"read","args":{"path":"/notes/a.txt","offset":10,"limit":50}},"timeout_ms":15000},"signature":"QMT6t45LO9coRLQssIHO8NZq5IXjSE7ky-u3qAOJeNI"}');

test("CONNECT protocol name format matches Go ConnectClientName contract", () => {
  const name = connectClientName(HOST_ID);
  assert.equal(name, `aic/1/${HOST_ID}`);
  assert.equal(CONNECT_PROTOCOL_VERSION, "aic/1");
  assert.equal(TOOL_PROTOCOL, "aic/1");
  assert.equal(parseConnectProtocolVersion(name), "aic/1");
  assert.equal(parseConnectProtocolVersion("aic/2/custom-instance/sub"), "aic/2");
  for (const bad of ["", "aic/1", "aic//x", "aic/1/", "host-aic-1", "aic/1/my device", " aic/1/x", "aic/v1/x", "aic/1..2/x"]) {
    assert.throws(() => parseConnectProtocolVersion(bad));
  }
});

test("protocol version labels use aic/ prefix and numeric segment comparison", () => {
  assert.equal(protocolVersionAtLeast("aic/1", "aic/1"), true);
  assert.equal(protocolVersionAtLeast("aic/1", "aic/1.1"), false); // min=aic/1.1 时 aic/1 进不来
  assert.equal(protocolVersionAtLeast("aic/1.1", "aic/1.1"), true);
  assert.equal(protocolVersionAtLeast("aic/1.2", "aic/1.1"), true);
  assert.equal(protocolVersionAtLeast("aic/1.10", "aic/1.2"), true);
  assert.equal(protocolVersionAtLeast("1", "aic/1"), false);
  assert.equal(protocolVersionAtLeast("aic/1", "1"), false);
  assert.equal(isProtocolVersionLabel("aic/1.1"), true);
  assert.equal(isProtocolVersionLabel("1.1"), false);
  assert.equal(isProtocolVersionLabel("aic/v1"), false);
});

test("DeriveKTool matches Go HKDF-SHA256 vector", async () => {
  assert.equal(await deriveKTool("dGVzdC1zZWNyZXQtMDEyMzQ1Njc4OWFiY2RlZg", "host_vec01"), "VMTmXHIBYWUnxQenEBwsqJKgDG_zZdAQXMRyksiwIIg");
  assert.equal(await deriveKTool("0123456789abcdef0123456789abcdef0123456789abcdef", HOST_ID), KTOOL);
});

test("NatsVerify accepts exact Go-signed envelopes and rejects tampering", async () => {
  const now = 1767200000000;
  const e1 = decodeEnvelopeBytes(JSON.stringify(R1));
  const e2 = decodeEnvelopeBytes(JSON.stringify(R2));
  await natsVerify(KTOOL, HOST_ID, R1.subject, e1, now);
  await natsVerify(KTOOL, HOST_ID, R2.subject, e2, now);

  const tampered = structuredClone(e1);
  tampered.request.exec.script = "return 1";
  await assert.rejects(natsVerify(KTOOL, HOST_ID, R1.subject, tampered, now), /signature/i);

  const badCaller = structuredClone(e1);
  badCaller.caller = UID.slice(0, -1) + "0";
  badCaller.subject = `u.${badCaller.caller}.hdn.${HOST_ID}.tools.req`;
  await assert.rejects(natsVerify(KTOOL, HOST_ID, badCaller.subject, badCaller, now), /unauthorized|signature/i);

  await assert.rejects(natsVerify(KTOOL, HOST_ID, R1.subject, e1, now + 20 * 60 * 1000), /validity window/i);
});

test("NatsVerify matches Go HTML-escaped canonical JSON (script with < > & U+2028)", async () => {
  const obj = {
    host_id: HOST_ID,
    subject: `u.${UID}.hdn.${HOST_ID}.tools.req`,
    caller: UID, origin: "sess_live_1", authorization_until_ms: 1767201800000, nonce: "n_escape", deadline_ms: 1767200015000,
    request: { protocol: "aic/1", request_id: "r_escape", action: "exec", exec: { script: 'if (a < b && a > 0) return "\u2028ok\u2029";', wait_ms: 15000 }, timeout_ms: 15000 },
    signature: "VHKdp5SA3uCSODxKF3xFNI2lCucVcHL68s39HWXDKYU",
  };
  const env = decodeEnvelopeBytes(JSON.stringify(obj));
  await natsVerify("test-escape-k-tool", HOST_ID, env.subject, env, 1767200000000);
});

test("NatsVerify and natsSign match Go vector carrying agent_id", async () => {
  const vecKTool = "mtqcsOOgw8OVZi6R-m5lP91zocaLGwSAC5BjacVSsg8"; // 与 esp/tests/testdata_vectors.h 的 AIC_TEST_KTOOL 同源
  const obj = JSON.parse('{"host_id":"0123456789abcdef0123456789abcdef0001","subject":"u.0123456789abcdef0123456789abcdef.hdn.0123456789abcdef0123456789abcdef0001.tools.req","caller":"0123456789abcdef0123456789abcdef","origin":"sess_agent_1","agent_id":"agent-001","authorization_until_ms":1798361800000,"nonce":"nonce-agent-007","deadline_ms":1798360060000,"request":{"protocol":"aic/1","request_id":"req-agent-1","action":"exec","exec":{"script":"echo $AIC_AGENTID","wait_ms":5000},"timeout_ms":10000},"signature":"7bJxyqTgfOxDqvkyGS0g67kRy4zVQLJ7lYmUUL6UDB4"}');
  const env = decodeEnvelopeBytes(JSON.stringify(obj));
  const now = 1798360000000;
  await natsVerify(vecKTool, HOST_ID, obj.subject, env, now);
  const resigned = await natsSign(vecKTool, obj);
  assert.equal(resigned.signature, obj.signature);
  await assert.rejects(natsVerify(vecKTool, HOST_ID, obj.subject, { ...env, agent_id: "agent-002" }, now), /signature/i);
  await assert.rejects(natsVerify(vecKTool, HOST_ID, obj.subject, { ...env, agent_id: "bad id" }, now), /unauthorized|validity/i);
});

test("NatsRelayVerify binds child target and parent route", async () => {
  const child = HOST_ID.slice(0, -4) + "0002";
  const unsigned = {
    host_id: child, relay_host_id: HOST_ID,
    subject: `u.${UID}.hdn.${HOST_ID}.tools.req`, caller: UID,
    authorization_until_ms: 1767201800000, nonce: "n_relay", deadline_ms: 1767200300000,
    request: { protocol: "aic/1", request_id: "r_relay", action: "exec", exec: { script: "return 1" } },
  };
  const signed = await natsSign(KTOOL, unsigned);
  const env = decodeEnvelopeBytes(JSON.stringify(signed));
  await natsRelayVerify(KTOOL, HOST_ID, env.subject, env, 1767200000000);
  await assert.rejects(natsVerify(KTOOL, HOST_ID, env.subject, env, 1767200000000), /destination/i);
  const tampered = { ...env, host_id: HOST_ID.slice(0, -4) + "0003" };
  await assert.rejects(natsRelayVerify(KTOOL, HOST_ID, env.subject, tampered, 1767200000000), /signature/i);
});

test("decodeEnvelopeBytes rejects unknown fields and null/non-object args", () => {
  const withExtra = { ...R1, extra: 1 };
  assert.throws(() => decodeEnvelopeBytes(JSON.stringify(withExtra)), /unknown field/i);
  const badArgs = structuredClone(R2);
  badArgs.request.fs.args = null;
  assert.throws(() => decodeEnvelopeBytes(JSON.stringify(badArgs)), /object/i);
});

test("parseDeviceCredential matches ParseDeviceCredential semantics", () => {
  const b64 = (obj) => Buffer.from(JSON.stringify(obj)).toString("base64url");
  const jwt = `${b64({ alg: "HS256", typ: "JWT" })}.${b64({ uid: UID, sub: UID, ver: 3, type: "static" })}.sig`;
  const composite = `${HOST_ID}.${jwt}.secret42`;
  const parsed = parseDeviceCredential(composite);
  assert.equal(parsed.hostID, HOST_ID);
  assert.equal(parsed.uid, UID);
  assert.equal(parsed.credVer, 3);
  assert.equal(parsed.secret, "secret42");
  assert.equal(parsed.credential, `${jwt}.secret42`);
  assert.equal(parsed.authToken, jwt);

  assert.throws(() => parseDeviceCredential(`${HOST_ID}.${jwt}`));
  assert.throws(() => parseDeviceCredential(`1123456789abcdef0123456789abcdef0001.${jwt}.s2`));
  assert.throws(() => parseDeviceCredential(`${HOST_ID}.${b64({ uid: UID, ver: 1, type: "access" })}.sig`));
});
