import { util } from '@kit.ArkTS';
import { ParsedCookie } from './Models';

export function jwtPayload(token: string): Record<string, Object> | null {
  const parts = token.split('.');
  if (parts.length !== 3) {
    return null;
  }
  try {
    let segment = parts[1].replace(/-/g, '+').replace(/_/g, '/');
    while (segment.length % 4 !== 0) {
      segment += '=';
    }
    const bytes = new util.Base64Helper().decodeSync(segment);
    const text = util.TextDecoder.create('utf-8').decodeToString(bytes);
    return JSON.parse(text) as Record<string, Object>;
  } catch (_) {
    return null;
  }
}

export function jwtType(token: string): string {
  const payload = jwtPayload(token);
  if (payload === null || payload['type'] === undefined) {
    return '';
  }
  return String(payload['type']);
}

export function jwtUID(token: string): string {
  const payload = jwtPayload(token);
  if (payload === null) {
    return '';
  }
  const raw = payload['uid'] === undefined ? String(payload['sub'] ?? '') : String(payload['uid']);
  return /^[0-9a-f]{32}$/.test(raw) ? raw : '';
}

export function jwtExpiresAt(token: string, fallback: number): number {
  const payload = jwtPayload(token);
  if (payload === null || payload['exp'] === undefined) {
    return fallback;
  }
  const value = Number(payload['exp']);
  return Number.isFinite(value) && value > 0 ? Math.round(value * 1000) : fallback;
}

function splitSetCookies(raw: string): string[] {
  const trimmed = raw.trim();
  if (trimmed.length === 0) {
    return [];
  }
  if (trimmed.startsWith('[')) {
    try {
      const values = JSON.parse(trimmed) as string[];
      return values.filter((item: string): boolean => item.trim().length > 0);
    } catch (_) {
    }
  }
  return trimmed.split(/,\s*(?=[!#$%&'*+\-.^_`|~0-9A-Za-z]+=)/)
    .filter((item: string): boolean => item.trim().length > 0);
}

export function parseCookie(line: string): ParsedCookie | null {
  const parts = line.split(';');
  if (parts.length === 0) {
    return null;
  }
  const separator = parts[0].indexOf('=');
  if (separator <= 0) {
    return null;
  }
  const cookie: ParsedCookie = {
    name: parts[0].substring(0, separator).trim(),
    value: parts[0].substring(separator + 1).trim(),
    path: '/',
    domain: '',
    secure: false,
    httpOnly: false
  };
  for (let index = 1; index < parts.length; index++) {
    const part = parts[index].trim();
    const equals = part.indexOf('=');
    const key = (equals < 0 ? part : part.substring(0, equals)).toLowerCase();
    const value = equals < 0 ? '' : part.substring(equals + 1);
    if (key === 'path' && value.startsWith('/')) {
      cookie.path = value;
    } else if (key === 'domain') {
      cookie.domain = value;
    } else if (key === 'secure') {
      cookie.secure = true;
    } else if (key === 'httponly') {
      cookie.httpOnly = true;
    }
  }
  return cookie;
}

export function responseCookies(raw: string, header: Object): ParsedCookie[] {
  let lines = splitSetCookies(raw);
  const headers = header as Record<string, Object>;
  const keys = Object.keys(headers);
  for (const key of keys) {
    if (key.toLowerCase() !== 'set-cookie') {
      continue;
    }
    const value = headers[key];
    if (Array.isArray(value)) {
      const items = value as Object[];
      for (const item of items) {
        lines = lines.concat(splitSetCookies(String(item)));
      }
    } else {
      lines = lines.concat(splitSetCookies(String(value)));
    }
  }
  const result: ParsedCookie[] = [];
  for (const line of lines) {
    const cookie = parseCookie(line);
    if (cookie !== null) {
      result.push(cookie);
    }
  }
  return result;
}

export function cookieHeaderCookies(raw: string): ParsedCookie[] {
  const result: ParsedCookie[] = [];
  for (const pair of raw.split(';')) {
    const separator = pair.indexOf('=');
    if (separator <= 0) {
      continue;
    }
    result.push({
      name: pair.substring(0, separator).trim(),
      value: pair.substring(separator + 1).trim(),
      path: '/',
      domain: '',
      secure: true,
      httpOnly: true
    });
  }
  return result;
}
