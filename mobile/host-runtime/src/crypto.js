// WebCrypto 实现，与 aic-pod/core/protocol 的 HKDF / HMAC 参数逐项对齐。
// 环境需自带 globalThis.crypto.subtle（WKWebView / ArkWeb / Node 22+ 均内置）。

const encoder = new TextEncoder();

export function utf8(text) {
  return encoder.encode(String(text));
}

export function toBase64Url(bytes) {
  const u8 = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  let binary = "";
  for (let i = 0; i < u8.length; i += 0x8000) {
    binary += String.fromCharCode(...u8.subarray(i, Math.min(i + 0x8000, u8.length)));
  }
  return btoa(binary).replaceAll("+", "-").replaceAll("/", "_").replace(/=+$/, "");
}

export function fromBase64Url(text) {
  if (typeof text !== "string") throw new Error("expected base64url string");
  const s = text.replace(/-/g, "+").replace(/_/g, "/");
  const padded = s + "=".repeat((4 - (s.length % 4)) % 4);
  let binary;
  try {
    binary = atob(padded);
  } catch {
    throw new Error("invalid base64url");
  }
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
  return out;
}

export function bytesToBase64(bytes) {
  const u8 = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  let binary = "";
  for (let i = 0; i < u8.length; i += 0x8000) {
    binary += String.fromCharCode(...u8.subarray(i, Math.min(i + 0x8000, u8.length)));
  }
  return btoa(binary);
}

export function base64ToBytes(text) {
  const binary = atob(String(text || ""));
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
  return out;
}

function subtle() {
  const s = globalThis.crypto?.subtle;
  if (!s) throw new Error("WebCrypto crypto.subtle is unavailable in this runtime");
  return s;
}

const HKDF_INFO = "aic/host/tool-request/v1";

// DeriveKTool：IKM = secret 的 UTF-8 字节，salt = host_id，info 固定串，32 字节输出 base64url。
export async function deriveKTool(secret, hostID) {
  if (!secret || !hostID) throw new Error("proto: secret and host_id are required");
  const base = await subtle().importKey("raw", utf8(secret), "HKDF", false, ["deriveBits"]);
  const bits = await subtle().deriveBits(
    { name: "HKDF", hash: "SHA-256", salt: utf8(hostID), info: utf8(HKDF_INFO) },
    base,
    256,
  );
  return toBase64Url(new Uint8Array(bits));
}

async function hmacKey(kTool, usages) {
  // Go signature() 用 []byte(key)，其中 key 是 DeriveKTool 返回的 base64url 字符串。
  return subtle().importKey("raw", utf8(kTool), { name: "HMAC", hash: "SHA-256" }, false, usages);
}

export async function hmacSign(kTool, messageText) {
  const key = await hmacKey(kTool, ["sign"]);
  const mac = await subtle().sign("HMAC", key, utf8(messageText));
  return toBase64Url(new Uint8Array(mac));
}

export async function hmacVerify(kTool, signature, messageText) {
  try {
    const key = await hmacKey(kTool, ["verify"]);
    return await subtle().verify("HMAC", key, fromBase64Url(signature), utf8(messageText));
  } catch {
    return false;
  }
}
