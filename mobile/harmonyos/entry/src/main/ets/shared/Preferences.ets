// 设备级偏好（主题 / 语言）的唯一事实源在原生壳：网页通过 aicHost 读写，原生设置页读写同一份。
// 主题取值 auto | light | dark（auto = 跟随系统），语言取值 system | zh-CN | en-US。

export const THEME_AUTO: string = 'auto';
export const THEME_LIGHT: string = 'light';
export const THEME_DARK: string = 'dark';
export const LOCALE_SYSTEM: string = 'system';
export const LOCALE_ZH_CN: string = 'zh-CN';
export const LOCALE_EN_US: string = 'en-US';

export interface ShellPreferences {
  theme: string;
  locale: string;
}

// 壳与网页之间的偏好通道：网页读当前值，网页写时由壳落库并广播。
export interface PreferencesHost {
  preferences: () => ShellPreferences;
  setPreference: (kind: string, value: string) => Promise<string>;
}

export function defaultPreferences(): ShellPreferences {
  return { theme: THEME_AUTO, locale: LOCALE_SYSTEM };
}

export function isTheme(value: string): boolean {
  return value === THEME_AUTO || value === THEME_LIGHT || value === THEME_DARK;
}

export function isLocale(value: string): boolean {
  return value === LOCALE_SYSTEM || value === LOCALE_ZH_CN || value === LOCALE_EN_US;
}

export function normalizeStoredTheme(raw: string): string {
  return isTheme(raw) ? raw : THEME_AUTO;
}

export function normalizeStoredLocale(raw: string): string {
  return isLocale(raw) ? raw : LOCALE_SYSTEM;
}

// 网页入参只接受规范取值，非法值必须报错而不是静默改写。
export function requireTheme(value: string): string {
  if (!isTheme(value)) {
    throw new Error('主题值无效，只支持 auto / light / dark。');
  }
  return value;
}

export function requireLocale(value: string): string {
  if (!isLocale(value)) {
    throw new Error('语言值无效，只支持 system / zh-CN / en-US。');
  }
  return value;
}

export function preferenceKind(kind: string): string {
  if (kind === 'theme' || kind === 'locale') {
    return kind;
  }
  throw new Error('未知的偏好类型：' + kind);
}

export function preferenceChanged(current: ShellPreferences, kind: string, value: string): boolean {
  if (preferenceKind(kind) === 'theme') {
    return current.theme !== value;
  }
  return current.locale !== value;
}

export function nextPreferences(current: ShellPreferences, kind: string, value: string): ShellPreferences {
  if (preferenceKind(kind) === 'theme') {
    return { theme: value, locale: current.locale };
  }
  return { theme: current.theme, locale: value };
}
