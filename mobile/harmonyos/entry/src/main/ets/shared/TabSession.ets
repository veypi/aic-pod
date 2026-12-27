// 单标签浏览器语义的纯数据与校验：只处理站内相对地址和 Profile session 文档。
// 正式 Profile 仍由网页只写到 UFS；这里只服务本机新 WebView 的冷启动恢复。

export interface TabSessionRecord {
  uid: string;
  url: string;
  session: string;
}

interface TabSessionBoot {
  url: string;
  session: string;
}

export function relativeTabURL(raw: string, server: string): string {
  const base = server.endsWith('/') ? server.substring(0, server.length - 1) : server;
  if (raw.length === 0 || raw.length > 8192 || /[\s\\]/.test(raw)) {
    return '';
  }
  const lower = raw.toLowerCase();
  const lowerBase = base.toLowerCase();
  let path = raw;
  if (lower.startsWith('http://') || lower.startsWith('https://')) {
    if (lower === lowerBase) {
      path = '/';
    } else if (lower.startsWith(lowerBase + '/')) {
      path = raw.substring(base.length);
    } else {
      return '';
    }
  }
  if (!path.startsWith('/') || path.startsWith('//')) {
    return '';
  }
  const cut = path.search(/[?#]/);
  const pathname = cut >= 0 ? path.substring(0, cut) : path;
  if (!pathname.startsWith('/') || pathname === '/login' || pathname === '/logout' ||
    pathname === '/vb' || pathname.startsWith('/vb/')) {
    return '';
  }
  return path;
}

export function validTabSessionJSON(raw: string): boolean {
  if (raw.length === 0) {
    return true;
  }
  if (raw.length > 4 * 1024 * 1024) {
    return false;
  }
  try {
    const parsed = JSON.parse(raw) as Record<string, Object>;
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return false;
    }
    return Number(parsed['v']) === 1;
  } catch (_) {
    return false;
  }
}

export function buildTabSession(server: string, uid: string, rawURL: string,
  session: string): TabSessionRecord | null {
  const path = relativeTabURL(rawURL, server);
  if (uid.length === 0 || path.length === 0 || !validTabSessionJSON(session)) {
    return null;
  }
  const record: TabSessionRecord = { uid: uid, url: path, session: session };
  return record;
}

export function tabSessionBootstrapJSON(record: TabSessionRecord | null): string {
  if (record === null) {
    return 'null';
  }
  const boot: TabSessionBoot = { url: record.url, session: record.session };
  return JSON.stringify(boot).replace(/\u2028/g, '\\u2028').replace(/\u2029/g, '\\u2029');
}
