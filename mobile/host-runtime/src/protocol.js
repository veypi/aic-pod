// AIC 工具信封线上契约的 JS 实现：protocol 与版本同源于 CONNECT_PROTOCOL_VERSION。
import { FaultError } from "./errors.js";
import { fromBase64Url, hmacSign, hmacVerify } from "./crypto.js";

// 平台要求的最低协议版本完整标签（唯一协议版本常量，形如 "aic/1" / "aic/1.1"）：
// CONNECT name = "<CONNECT_PROTOCOL_VERSION>/<instance>"，数值门禁 client >= server.min。
export const CONNECT_PROTOCOL_VERSION = "aic/1";
// 工具信封 protocol 标识与 HMAC 域分隔前缀（主版本族标签：取完整版本标签剥 aic/ 后的首段）。
export const TOOL_PROTOCOL = `aic/${CONNECT_PROTOCOL_VERSION.slice("aic/".length).split(".")[0]}`;
export const CONNECT_PROTOCOL_UPGRADE_CODE = "protocol_upgrade_required";

const VERSION_SEG_RE = /^\d+(\.\d+)*$/;
const VERSION_LABEL_RE = /^aic\/\d+(\.\d+)*$/;

export function isProtocolVersionLabel(value) {
  if (typeof value !== "string" || !VERSION_LABEL_RE.test(value)) return false;
  const segs = value.slice("aic/".length).split(".");
  return segs.every((s) => Number.isSafeInteger(Number(s)) && Number(s) <= Number.MAX_SAFE_INTEGER);
}

function labelSegments(label) {
  if (!isProtocolVersionLabel(label)) return null;
  return label.slice("aic/".length).split(".").map(Number);
}

// compareProtocolVersion：两个完整版本标签（如 "aic/1.10" > "aic/1.2"、"aic/1" == "aic/1.0"）
// 按数字段数值比较；缺少 aic/ 前缀或格式非法返回 NaN。
export function compareProtocolVersion(a, b) {
  const va = labelSegments(a);
  const vb = labelSegments(b);
  if (!va || !vb) return NaN;
  const n = Math.max(va.length, vb.length);
  for (let i = 0; i < n; i++) {
    const x = i < va.length ? va[i] : 0;
    const y = i < vb.length ? vb[i] : 0;
    if (x < y) return -1;
    if (x > y) return 1;
  }
  return 0;
}

export function protocolVersionAtLeast(clientVer, minVer) {
  return compareProtocolVersion(clientVer, minVer) >= 0;
}

export function isProtocolUpgradeRequired(message) {
  return String(message || "").includes(CONNECT_PROTOCOL_UPGRADE_CODE);
}

export function connectClientName(instance) {
  return `${CONNECT_PROTOCOL_VERSION}/${String(instance)}`;
}

export function parseConnectProtocolVersion(clientName) {
  if (typeof clientName !== "string" || !clientName || clientName !== clientName.trim()) {
    throw new FaultError("invalid_argument", "invalid client protocol declaration");
  }
  const parts = clientName.split("/");
  if (parts.length < 3 || parts[0] !== "aic" || !VERSION_SEG_RE.test(parts[1]) || !parts[2] || parts.slice(2).some((s) => !s || /\s/.test(s))) {
    throw new FaultError("invalid_argument", `invalid client protocol name ${clientName}`);
  }
  return `aic/${parts[1]}`;
}
export const MAX_MESSAGE_BYTES = 1 << 20;

export const ActionExec = "exec";
export const ActionFS = "fs";
export const ActionCancel = "cancel";

const ID_RE = /^[A-Za-z0-9_:-]{1,128}$/;
const NAME_RE = /^[a-z][a-zA-Z0-9_.-]{0,63}$/;
const OWNER_RE = /^[0-9a-f]{32}$/;

export const validID = (v) => typeof v === "string" && ID_RE.test(v);
export const validName = (v) => typeof v === "string" && NAME_RE.test(v);

export function validHostOwnerID(v) {
  return typeof v === "string" && OWNER_RE.test(v);
}

export function validHostID(v) {
  return typeof v === "string" && v.length === 36 &&
    validHostOwnerID(v.slice(0, 32)) && v.slice(32) !== "0000" &&
    /^[0-9]{4}$/.test(v.slice(32));
}

export function natsSubject(uid, hostID) {
  if (!uid || !hostID || /[.*>\s]/.test(uid + hostID)) {
    throw new FaultError("invalid_argument", "invalid destination");
  }
  return `u.${uid}.hdn.${hostID}.tools.req`;
}

// 工具收件订阅统一为精确 tools.req（不再用 > 通配把信令混在一起）。
export function hostInboxSubject(uid, hostID) {
  return natsSubject(uid, hostID);
}

export function capsSubject(uid, hostID, _credVer) {
  return `u.${uid}.hup.${hostID}.caps`;
}

export function presenceSubject(uid, hostID, _credVer) {
  return `u.${uid}.hup.${hostID}.presence`;
}

function decodeJWTPart(part) {
  try {
    const text = new TextDecoder().decode(fromBase64Url(part));
    const obj = JSON.parse(text);
    if (!obj || typeof obj !== "object" || Array.isArray(obj)) throw new Error("payload not object");
    return obj;
  } catch (err) {
    throw new FaultError("invalid_argument", "device credential payload: " + String(err?.message || err));
  }
}

// 与 ParseDeviceCredential 对齐：composite = <36位host_id>.<四段credential>。
export function parseDeviceCredential(composite) {
  if (typeof composite !== "string" || !composite.trim()) {
    throw new FaultError("invalid_argument", "device credential is required");
  }
  const trimmed = composite.trim();
  const dot = trimmed.indexOf(".");
  if (dot < 0) throw new FaultError("invalid_argument", "invalid device credential format");
  const hostID = trimmed.slice(0, dot);
  const credential = trimmed.slice(dot + 1);
  if (!validHostID(hostID)) throw new FaultError("invalid_argument", "invalid device host id");
  const parts = credential.split(".");
  if (parts.length !== 4 || !parts[3]) {
    throw new FaultError("invalid_argument", "invalid 4-segment vbase credential");
  }
  const claims = decodeJWTPart(parts[1]);
  const uid = claims.uid || claims.sub || "";
  const ver = Number(claims.ver);
  if (!validHostOwnerID(uid) || !Number.isSafeInteger(ver) || ver <= 0) {
    throw new FaultError("invalid_argument", "device credential payload missing uid/ver");
  }
  if (hostID.slice(0, 32) !== uid) {
    throw new FaultError("invalid_argument", "credential owner does not match host id");
  }
  if (claims.type && claims.type !== "static") {
    throw new FaultError("invalid_argument", "device credential is not a static key");
  }
  return {
    hostID,
    uid,
    credVer: ver,
    secret: parts[3],
    credential,
    authToken: parts.slice(0, 3).join("."),
  };
}

function byteLength(text) {
  return new TextEncoder().encode(text).length;
}

function requirePlainObject(v, label) {
  if (v === null || typeof v !== "object" || Array.isArray(v)) {
    throw new FaultError("invalid_argument", `${label} must be an object`);
  }
}

function checkAllowedKeys(obj, allowed, label) {
  for (const k of Object.keys(obj)) {
    if (!allowed.has(k)) throw new FaultError("invalid_argument", `unknown field ${label}.${k}`);
  }
}

const ENVELOPE_KEYS = new Set([
  "host_id", "relay_host_id", "subject", "caller", "origin", "agent_id", "scope", "authorization_until_ms",
  "grant_approved", "nonce", "deadline_ms", "request", "signature",
]);
const REQUEST_KEYS = new Set([
  "protocol", "request_id", "action", "exec", "fs", "cancel_id", "timeout_ms",
]);
const EXEC_KEYS = new Set(["script", "workdir", "stdin", "nosandbox", "wait_ms"]);
const FS_KEYS = new Set(["method", "action", "args"]);

// 模拟 protocol.Decode（DisallowUnknownFields + UseNumber 语义下整数精度安全）的严格解析。
export function decodeEnvelopeBytes(text) {
  if (typeof text !== "string" || text.length === 0 || byteLength(text) > MAX_MESSAGE_BYTES) {
    throw new FaultError("invalid_argument", "Expected bounded JSON object");
  }
  const trimmed = text.trim();
  if (!trimmed || trimmed === "null") throw new FaultError("invalid_argument", "Expected bounded JSON object");
  let raw;
  try {
    raw = JSON.parse(trimmed);
  } catch (err) {
    throw new FaultError("invalid_argument", String(err?.message || err));
  }
  requirePlainObject(raw, "envelope");
  checkAllowedKeys(raw, ENVELOPE_KEYS, "");
  requirePlainObject(raw.request, "request");
  checkAllowedKeys(raw.request, REQUEST_KEYS, "request");
  const req = raw.request;
  if (req.exec !== undefined) {
    requirePlainObject(req.exec, "request.exec");
    checkAllowedKeys(req.exec, EXEC_KEYS, "request.exec");
  }
  if (req.fs !== undefined) {
    requirePlainObject(req.fs, "request.fs");
    checkAllowedKeys(req.fs, FS_KEYS, "request.fs");
    if (req.fs.args !== undefined) requirePlainObject(req.fs.args, "request.fs.args");
  }
  return normalizeEnvelope(raw);
}

// canonical 构造：字段插入顺序即 Go struct 声明序，omitempty 规则一致。
export function canonicalExecPayload(p) {
  const out = { script: String(p.script) };
  if (p.workdir) out.workdir = String(p.workdir);
  if (p.stdin) out.stdin = String(p.stdin);
  if (p.nosandbox) out.nosandbox = true;
  if (p.wait_ms) out.wait_ms = Number(p.wait_ms);
  return out;
}

export function canonicalFSInvocation(f) {
  const out = { method: String(f.method) };
  if (f.action) out.action = String(f.action);
  out.args = f.args;
  return out;
}

export function canonicalToolRequest(r) {
  const out = { protocol: String(r.protocol), request_id: String(r.request_id), action: String(r.action) };
  if (r.exec !== undefined && r.exec !== null) out.exec = canonicalExecPayload(r.exec);
  if (r.fs !== undefined && r.fs !== null) out.fs = canonicalFSInvocation(r.fs);
  if (r.cancel_id) out.cancel_id = String(r.cancel_id);
  if (r.timeout_ms) out.timeout_ms = Number(r.timeout_ms);
  return out;
}

export function canonicalEnvelope(env, signatureText = "") {
  const out = { host_id: String(env.host_id) };
  if (env.relay_host_id) out.relay_host_id = String(env.relay_host_id);
  out.subject = String(env.subject);
  out.caller = String(env.caller);
  if (env.origin) out.origin = String(env.origin);
  if (env.agent_id) out.agent_id = String(env.agent_id);
  if (env.scope) out.scope = String(env.scope);
  out.authorization_until_ms = Number(env.authorization_until_ms);
  if (env.grant_approved) out.grant_approved = true;
  out.nonce = String(env.nonce);
  out.deadline_ms = Number(env.deadline_ms);
  out.request = canonicalToolRequest(env.request);
  out.signature = signatureText;
  return out;
}

// normalizeEnvelope 返回规范字段副本（未知字段已在 decode 阶段拒绝）。
export function normalizeEnvelope(raw) {
  return canonicalEnvelope({
    ...raw,
    request: canonicalToolRequest(raw.request),
  }, raw.signature || "");
}

export function validateToolRequest(r) {
  if (!validID(r.request_id) || r.timeout_ms < 0 || r.timeout_ms > 1800000) {
    throw new FaultError("invalid_argument", "Invalid request identity or timeout");
  }
  if (r.exec != null && r.action !== ActionExec) {
    throw new FaultError("invalid_argument", "exec payload requires action=exec");
  }
  if (r.fs != null && r.action !== ActionFS) {
    throw new FaultError("invalid_argument", "fs payload requires action=fs");
  }
  if (r.cancel_id && r.action !== ActionCancel) {
    throw new FaultError("invalid_argument", "cancel_id requires action=cancel");
  }
  if (r.action === ActionExec) {
    const p = r.exec;
    if (p == null || typeof p.script !== "string" || p.script.length === 0 ||
      byteLength(p.script) > MAX_MESSAGE_BYTES / 2 || (p.workdir && byteLength(p.workdir) > 4096) ||
      (p.stdin && byteLength(p.stdin) > MAX_MESSAGE_BYTES / 2) || (p.wait_ms ?? 0) < 0) {
      throw new FaultError("invalid_argument", "Invalid exec arguments");
    }
    return;
  }
  if (r.action === ActionFS) {
    const f = r.fs;
    if (f == null || !validName(f.method)) throw new FaultError("invalid_argument", "Invalid fs method");
    if (f.method === "text" && !validName(f.action)) {
      throw new FaultError("invalid_argument", "Invalid text fs action");
    }
    if (f.method !== "text" && f.action) {
      throw new FaultError("invalid_argument", "fs action requires method=text");
    }
    requirePlainObject(f.args, "args");
    return;
  }
  if (r.action === ActionCancel) {
    if (!validID(r.cancel_id)) throw new FaultError("invalid_argument", "Invalid cancellation identity");
    return;
  }
  throw new FaultError("unsupported", "Unknown transport action");
}

// Go encoding/json 默认开启 EscapeHTML（< > & 转义为 \u00xx）且总是转义 U+2028/U+2029；
// JS JSON.stringify 不转义这几个字符，必须先规范化再算 HMAC，否则含 > / < / & 的脚本验签必错。
export function goJSONMarshal(value) {
  return JSON.stringify(value)
    .replaceAll("&", "\\u0026")
    .replaceAll("<", "\\u003c")
    .replaceAll(">", "\\u003e")
    .replaceAll("\u2028", "\\u2028")
    .replaceAll("\u2029", "\\u2029");
}

// NatsSign：先清 Signature 再对 canonical JSON 做 HMAC-SHA256。
export async function natsSign(kTool, env) {
  const payload = TOOL_PROTOCOL + "\n" + goJSONMarshal(canonicalEnvelope(env, ""));
  const signatureText = await hmacSign(kTool, payload);
  const signed = canonicalEnvelope(env, signatureText);
  return signed;
}

// NatsVerify / NatsRelayVerify：与 Go 完全一致的窗口、双目标、caller 绑定与 HMAC 校验。
export async function natsVerify(kTool, hostID, subject, env, nowMs) {
  return verifyNatsEnvelope(kTool, hostID, subject, env, nowMs, false);
}

export async function natsRelayVerify(kTool, hostID, subject, env, nowMs) {
  return verifyNatsEnvelope(kTool, hostID, subject, env, nowMs, true);
}

async function verifyNatsEnvelope(kTool, hostID, subject, env, nowMs, relay) {
  const scope = env.scope || "";
  const origin = env.origin || "";
  const agentId = env.agent_id || "";
  const relayHost = env.relay_host_id || "";
  const validTarget = relay
    ? relayHost === hostID && env.host_id && env.host_id !== hostID
    : relayHost === "" && env.host_id === hostID;
  const slack = 2 * 60 * 1000;
  const authWindow = 30 * 60 * 1000 + slack;
  const deadlineHorizon = 15 * 60 * 1000;
  if ((scope && scope !== "fs") || (origin && !validID(origin)) || (agentId && !validID(agentId)) ||
    env.authorization_until_ms < env.deadline_ms ||
    env.authorization_until_ms > nowMs + authWindow || !validTarget || env.subject !== subject ||
    !validID(env.caller) || !validID(env.nonce) ||
    env.deadline_ms <= nowMs - slack || env.deadline_ms > nowMs + deadlineHorizon) {
    throw new FaultError("unauthorized", "Invalid request destination, identity or validity window");
  }
  if (env.subject !== natsSubject(env.caller, hostID)) {
    throw new FaultError("unauthorized", "Caller does not match request destination");
  }
  if (!env.request || env.request.protocol !== TOOL_PROTOCOL) {
    throw new FaultError("unsupported", "Invalid request protocol");
  }
  validateToolRequest(env.request);
  if (kTool === null || kTool === undefined) return; // 会话票据模式：免 HMAC（tools.req 仅平台可发布）
  const payload = TOOL_PROTOCOL + "\n" + goJSONMarshal(canonicalEnvelope(env, ""));
  const ok = await hmacVerify(kTool, env.signature, payload);
  if (!ok) throw new FaultError("unauthorized", "Invalid request signature");
}

export async function natsVerifyUnsigned(hostID, subject, env, nowMs) {
  if (env.signature) throw new FaultError("unauthorized", "Unexpected signature on unsigned channel");
  return verifyNatsEnvelope(null, hostID, subject, env, nowMs, false);
}

function canonicalFault(fault) {
  const out = {};
  if (fault.effect) out.effect = String(fault.effect);
  out.code = String(fault.code || "internal");
  out.message = String(fault.message || out.code);
  if (fault.details !== undefined) out.details = fault.details;
  return out;
}

export function replyOK(id, result) {
  const out = { protocol: TOOL_PROTOCOL, request_id: String(id || "") };
  if (result !== undefined) out.result = result;
  return out;
}

export function replyError(id, fault, partialResult) {
  const out = { protocol: TOOL_PROTOCOL, request_id: String(id || "") };
  if (partialResult !== undefined) out.result = partialResult;
  out.error = canonicalFault(fault);
  return out;
}
