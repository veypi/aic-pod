import { common } from '@kit.AbilityKit';
import { preferences } from '@kit.ArkData';
import { DEFAULT_SERVER, normalizeServer, normalizeServerHistory } from './Models';
import { normalizeStoredLocale, normalizeStoredTheme } from './Preferences';

const SETTINGS_NAME: string = 'ivec_ai_settings';

export interface ShellSettings {
  server: string;
  servers: string[];
  theme: string;
  language: string;
  consentAt: number;
}

export class AppSettings {
  static async load(context: common.UIAbilityContext): Promise<ShellSettings> {
    const store = await preferences.getPreferences(context, { name: SETTINGS_NAME });
    const raw = String(await store.get('server', DEFAULT_SERVER));
    let server = DEFAULT_SERVER;
    try {
      server = normalizeServer(raw);
    } catch (_) {
    }
    let history: string[] = [];
    const rawHistory = String(await store.get('server_history', '[]'));
    try {
      const parsed = JSON.parse(rawHistory) as string[];
      if (Array.isArray(parsed)) {
        history = parsed;
      }
    } catch (_) {
    }
    const rawTheme = String(await store.get('theme', 'auto'));
    const rawLanguage = String(await store.get('language', 'system'));
    const theme = normalizeStoredTheme(rawTheme);
    const language = normalizeStoredLocale(rawLanguage);
    if (rawTheme !== theme) {
      await store.put('theme', theme);
      await store.flush();
    }
    return {
      server: server,
      servers: normalizeServerHistory(history, server),
      theme: theme,
      language: language,
      consentAt: Number(await store.get('consent_at', 0))
    };
  }

  static async save(context: common.UIAbilityContext, settings: ShellSettings): Promise<void> {
    const store = await preferences.getPreferences(context, { name: SETTINGS_NAME });
    await store.put('server', settings.server);
    await store.put('server_history', JSON.stringify(normalizeServerHistory(settings.servers, settings.server)));
    await store.put('theme', settings.theme);
    await store.put('language', settings.language);
    await store.put('consent_at', settings.consentAt);
    await store.flush();
  }
}
