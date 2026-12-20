export const DEFAULT_SERVER: string = 'https://ivec-ai.com';
export const WORKSPACE_PATH: string = '/';

export interface AuthUser {
  id: string;
  username: string;
  nickname: string;
}

export interface AuthCredentials {
  accessToken: string;
  refreshToken: string;
  accessCookieName: string;
  refreshCookieName: string;
  user: AuthUser;
  expiresAt: number;
  // 会话到期提示 cookie（vb_expires，非 HttpOnly）：登录 / 刷新响应的 Set-Cookie 原样带下来，
  // 壳转发给 WebView，网页端用它判断「有没有会话、是否已到期」（零请求短路）。旧档案没有该字段。
  sessionExpiryCookie?: ParsedCookie;
}

export interface AuthState {
  signedIn: boolean;
  user: AuthUser | null;
  expiresAt: number;
}

export function credentialsNeedRefresh(credentials: AuthCredentials, now: number = Date.now(),
  withinMs: number = 30000): boolean {
  return credentials.expiresAt <= now + withinMs;
}

export interface ParsedCookie {
  name: string;
  value: string;
  path: string;
  domain: string;
  secure: boolean;
  httpOnly: boolean;
}

export interface AuthProvider {
  code: string;
  name: string;
  icon: string;
  flow: string;
}

export interface LegalDocument {
  kind: string;
  url: string;
  titleKey: string;
}

export interface AuthConfig {
  passwordLoginEnabled: boolean;
  emailCodeEnabled: boolean;
  smsCodeEnabled: boolean;
  requireEmail: boolean;
  requirePhone: boolean;
  emailEnabled: boolean;
  smsEnabled: boolean;
  termsURL: string;
  privacyURL: string;
}

export function emptyAuthConfig(): AuthConfig {
  return {
    passwordLoginEnabled: true,
    emailCodeEnabled: false,
    smsCodeEnabled: false,
    requireEmail: false,
    requirePhone: false,
    emailEnabled: false,
    smsEnabled: false,
    termsURL: '',
    privacyURL: ''
  };
}

export function signedOutState(): AuthState {
  return {
    signedIn: false,
    user: null,
    expiresAt: 0
  };
}

export function displayName(user: AuthUser | null): string {
  if (user === null) {
    return '';
  }
  if (user.nickname.length > 0) {
    return user.nickname;
  }
  if (user.username.length > 0) {
    return user.username;
  }
  return user.id;
}

export function normalizeServer(raw: string): string {
  let value = raw.trim();
  while (value.endsWith('/')) {
    value = value.substring(0, value.length - 1);
  }
  const match = /^(https?):\/\/([a-zA-Z0-9.-]+|\[[0-9a-fA-F:]+\])(:[0-9]{1,5})?$/.exec(value);
  if (match === null) {
    throw new Error('服务地址无效。请输入 http(s)://主机[:端口]，不要带路径。');
  }
  const scheme = match[1].toLowerCase();
  const host = match[2].toLowerCase();
  let port = match[3] === undefined ? '' : match[3].substring(1);
  if (port.length > 0) {
    const number = Number(port);
    if (number < 1 || number > 65535) {
      throw new Error('服务地址端口无效。');
    }
  }
  if ((scheme === 'https' && port === '443') || (scheme === 'http' && port === '80')) {
    port = '';
  }
  return `${scheme}://${host}${port.length > 0 ? ':' + port : ''}`;
}

export const SERVER_HISTORY_LIMIT: number = 8;

/** 历史服务器只保存合法完整 origin，去重并把最近使用项放在最前。 */
export function rememberServer(server: string, history: string[]): string[] {
  const current = normalizeServer(server);
  const result: string[] = [current];
  for (const item of history) {
    try {
      const normalized = normalizeServer(item);
      if (normalized !== current && !result.includes(normalized)) {
        result.push(normalized);
      }
    } catch (_) {
    }
    if (result.length >= SERVER_HISTORY_LIMIT) {
      break;
    }
  }
  return result.slice(0, SERVER_HISTORY_LIMIT);
}

export function normalizeServerHistory(history: string[], current: string): string[] {
  return rememberServer(current, history);
}

export function sitePath(server: string, path: string): string {
  if (path.startsWith('http://') || path.startsWith('https://')) {
    return path;
  }
  return server + (path.startsWith('/') ? path : '/' + path);
}

export function sameOrigin(raw: string, server: string): boolean {
  const value = raw.toLowerCase();
  const base = server.toLowerCase() + '/';
  return value === server.toLowerCase() || value.startsWith(base);
}

export function absoluteDocumentURL(server: string, raw: string): string {
  if (raw.startsWith('http://') || raw.startsWith('https://')) {
    return raw;
  }
  return sitePath(server, raw);
}
