/**
 * 移动端 JS Host 桥 envelope / 回包 / 凭证辅助纯函数。
 * 只使用标准 JS 语义与显式类型，不依赖 HarmonyOS runtime，方便 node 直接测试。
 */

export class MobileHostError extends Error {
  readonly code: string;

  constructor(code: string, message: string) {
    super(message);
    this.name = 'MobileHostError';
    this.code = code;
  }
}

export interface MobileHostInbound {
  kind: string; // 'invoke' | 'status' | 'stop'
  id: string;
  method: string;
  params: Record<string, Object>;
  status: Object | null;
}

export interface CompositeCredential {
  hostId: string;
  credential: string;
  authToken: string;
  uid: string;
  expiresAt?: number; // JWT exp（毫秒）
}

function decodeBase64URLJSON(segment: string): Record<string, Object> | null {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
  const normalized = segment.replace(/-/g, '+').replace(/_/g, '/');
  let value = 0;
  let bits = 0;
  let text = '';
  for (let i = 0; i < normalized.length; i++) {
    const index = alphabet.indexOf(normalized[i]);
    if (index < 0) {
      return null;
    }
    value = (value << 6) | index;
    bits += 6;
    if (bits >= 8) {
      bits -= 8;
      text += String.fromCharCode((value >> bits) & 0xff);
    }
  }
  try {
    return JSON.parse(text) as Record<string, Object>;
  } catch (_) {
    return null;
  }
}

function isPlainObject(value: Object | undefined | null): boolean {
  return value !== undefined && value !== null && typeof value === 'object' && !Array.isArray(value);
}

/** 解析 JS 发来的 JSON 字符串 envelope；params 兼容 JSON 对象或 JSON 字符串。 */
export function parseMobileHostMessage(raw: string): MobileHostInbound {
  if (typeof raw !== 'string' || raw.length === 0) {
    throw new MobileHostError('invalid_argument', 'Bridge message must be a non-empty JSON string');
  }
  let root: Record<string, Object>;
  try {
    const parsed = JSON.parse(raw) as Object;
    if (!isPlainObject(parsed)) {
      throw new Error('envelope is not an object');
    }
    root = parsed as Record<string, Object>;
  } catch (_) {
    throw new MobileHostError('invalid_argument', 'Bridge message is not valid JSON');
  }

  const type = typeof root['type'] === 'string' ? String(root['type']) : '';
  if (type === 'invoke') {
    const id = root['id'] !== undefined && root['id'] !== null ? String(root['id']) : '';
    const method = root['method'] !== undefined && root['method'] !== null ? String(root['method']) : '';
    if (id.length === 0 || method.length === 0) {
      throw new MobileHostError('invalid_argument', 'invoke requires non-empty id and method');
    }
    let params: Record<string, Object> = {};
    const rawParams = root['params'];
    if (rawParams !== undefined && rawParams !== null) {
      if (typeof rawParams === 'string') {
        try {
          const decoded = JSON.parse(rawParams) as Object;
          if (isPlainObject(decoded)) {
            params = decoded as Record<string, Object>;
          }
        } catch (_) {
          throw new MobileHostError('invalid_argument', 'invoke params string is not valid JSON');
        }
      } else if (isPlainObject(rawParams)) {
        params = rawParams as Record<string, Object>;
      }
    }
    return { kind: 'invoke', id: id, method: method, params: params, status: null };
  }
  if (type === 'status') {
    const emptyStatus: Record<string, Object> = {};
    const emptyParams: Record<string, Object> = {};
    const status = isPlainObject(root['status']) ? root['status'] as Object : emptyStatus;
    return { kind: 'status', id: '', method: '', params: emptyParams, status: status };
  }
  if (type === 'stop') {
    const emptyParams: Record<string, Object> = {};
    return { kind: 'stop', id: '', method: '', params: emptyParams, status: null };
  }
  throw new MobileHostError('invalid_argument', `Unsupported bridge message type: ${type}`);
}

function escapeJsLineSeparators(json: string): string {
  return json.replace(/\u2028/g, '\\u2028').replace(/\u2029/g, '\\u2029');
}

export function buildReplyEnvelope(id: string, result: Object | null): Record<string, Object> {
  const emptyResult: Record<string, Object> = {};
  return {
    'type': 'reply',
    'id': id,
    'ok': true,
    'result': result === null ? emptyResult : result
  };
}

export function buildErrorEnvelope(id: string, code: string, message: string): Record<string, Object> {
  const safeCode = code.length > 0 ? code : 'internal';
  const detail: Record<string, Object> = {
    'code': safeCode,
    'message': message.length > 0 ? message : 'Native bridge call failed'
  };
  return {
    'type': 'reply',
    'id': id,
    'ok': false,
    'error': detail
  };
}

/** 回包脚本：window.__aicMobileHostReceive(<json 对象字面量>)。 */
export function buildReceiveScript(envelope: Record<string, Object>): string {
  const json = escapeJsLineSeparators(JSON.stringify(envelope));
  return `window.__aicMobileHostReceive(${json})`;
}

/** start 接收 JSON 字符串字面量：window.aicMobileHost.start(<JSON.stringify(configJSON)>)。 */
export function buildStartScript(configJSON: string): string {
  const literal = escapeJsLineSeparators(JSON.stringify(configJSON));
  return `window.aicMobileHost && window.aicMobileHost.start(${literal})`;
}

export function buildTickScript(): string {
  return 'window.aicMobileHost && window.aicMobileHost.tick()';
}

export function buildStopScript(): string {
  return 'window.aicMobileHost && window.aicMobileHost.stop()';
}

/** 解析 `<36位host_id>.<4段credential>` composite，返回前 3 段 JWT authToken。 */
export function parseCompositeCredential(composite: string): CompositeCredential | null {
  if (typeof composite !== 'string') {
    return null;
  }
  const trimmed = composite.trim();
  const dot = trimmed.indexOf('.');
  if (dot !== 36) {
    return null;
  }
  const hostId = trimmed.substring(0, dot);
  if (!/^[0-9a-f]{32}[0-9]{4}$/.test(hostId) || hostId.substring(32) === '0000') {
    return null;
  }
  const credential = trimmed.substring(dot + 1);
  const parts = credential.split('.');
  if (parts.length !== 4) {
    return null;
  }
  for (const part of parts) {
    if (part.length === 0 || !/^[A-Za-z0-9_-]+$/.test(part)) {
      return null;
    }
  }
  const payload = decodeBase64URLJSON(parts[1]);
  if (payload === null) {
    return null;
  }
  const exp = Number(payload['exp']);
  return {
    hostId: hostId,
    credential: credential,
    authToken: parts.slice(0, 3).join('.'),
    uid: hostId.substring(0, 32),
    expiresAt: Number.isFinite(exp) ? exp * 1000 : undefined
  };
}

/** App 版本规范成 vX.Y.Z（平台对 harmonyos 只放行 va.b.c 格式）。 */
export function normalizeAgentVersion(versionName: string): string {
  const cleaned = (versionName || '').trim().replace(/^v+/, '');
  return /^[0-9]+\.[0-9]+\.[0-9]+$/.test(cleaned) ? `v${cleaned}` : 'v0.1.0';
}

/** ttl_seconds=0 时客户端默认 10 年期限；不是派生模式。 */
export const DEFAULT_HOST_ISSUE_TTL_SECONDS: number = 315360000;

/** 工作区 UI 桥方法名（必须与 AicHostBridge 方法正则 ^[a-z_]+$ 一致）。 */
export const WORKSPACE_UI_RESULT_METHOD: string = 'mobile_ui_result';

export interface MobileUIResultData {
  ok: boolean;
  valueJSON: string;
  message: string;
}

/** 解析工作区 WebView 回传的 UI 脚本结果 params（纯函数，可在 Node 直接测）。 */
export function parseMobileUIResultParams(params: Record<string, Object>): MobileUIResultData {
  return {
    ok: params['ok'] === true,
    valueJSON: typeof params['value_json'] === 'string' ? String(params['value_json']) : '',
    message: typeof params['message'] === 'string' ? String(params['message']) : ''
  };
}

/**
 * 构造在工作区 WebView 内执行的桥调用脚本：script === null 时查 aicHost.ui.tabs(tabID)，
 * 否则执行 aicHost.ui.exec(tabID, script, ctx)。结果经现成的 aicHostNative.post 通道回传，不依赖 ArkWeb runJavaScript 的 Promise 返回值。
 */
export function buildWorkspaceUIInvokeScript(callID: string, tabID: number, script: string | null,
  ctx: Record<string, string> = {}): string {
  if (!Number.isInteger(tabID) || tabID < 0) {
    throw new MobileHostError('invalid_argument', 'tab_id must be a non-negative integer');
  }
  if (callID.trim().length === 0) {
    throw new MobileHostError('invalid_argument', 'callID is required');
  }
  const idLit = JSON.stringify(callID);
  const methodLit = JSON.stringify(WORKSPACE_UI_RESULT_METHOD);
  const branch = script === null
    ? `var u = globalThis.aicHost && globalThis.aicHost.ui; if (!u || typeof u.tabs !== 'function') throw new Error('window.aicHost.ui.tabs is not ready'); return u.tabs(${tabID});`
    : `var u = globalThis.aicHost && globalThis.aicHost.ui; if (!u || typeof u.exec !== 'function') throw new Error('window.aicHost.ui.exec is not ready'); return u.exec(${tabID}, ${JSON.stringify(script)}, ${JSON.stringify(ctx)});`;
  return `(function() {
  var cid = ${idLit};
  function done(params) {
    try {
      window.aicHostNative.post(JSON.stringify({ id: cid, method: ${methodLit}, params: params }));
    } catch (_) {}
  }
  Promise.resolve().then(function() {
    ${branch}
  }).then(function(v) {
    var valJSON = JSON.stringify(v === undefined ? null : v);
    done({ call_id: cid, ok: true, value_json: valJSON, message: '' });
  }, function(e) {
    done({ call_id: cid, ok: false, value_json: '', message: String(e && e.message ? e.message : e) });
  });
})()`;
}

/** /api/link/ensure 请求体：只创建/复用 Host，绝不携带 Credential 或 lifetime。 */
export function buildHostEnsureBody(deviceUUID: string, name: string, type: string,
  os: string, parentHostID: string): Record<string, string> {
  return {
    'device_uuid': deviceUUID,
    'name': name,
    'type': type,
    'os': os,
    'parent_host_id': parentHostID
  };
}

/** /api/link/issue 请求体：仅顶级 Host 调用，ttlSeconds=0 归一为 10 年。 */
export function buildHostIssueBody(hostID: string, ttlSeconds: number): Record<string, Object> {
  return {
    'host_id': hostID,
    'ttl_seconds': ttlSeconds === 0 ? DEFAULT_HOST_ISSUE_TTL_SECONDS : ttlSeconds
  };
}

/** 本地已有同一顶级 Host、同一账号的有效 composite 时，日常启动不重复 Issue。 */
export function shouldReuseLocalComposite(localComposite: string | null, uid: string,
  hostId: string): boolean {
  if (localComposite === null || uid.length === 0 || hostId.length === 0) {
    return false;
  }
  const parsed = parseCompositeCredential(localComposite);
  return parsed !== null && parsed.uid === uid && parsed.hostId === hostId &&
    parsed.expiresAt !== undefined && parsed.expiresAt > Date.now() + 60000;
}
