import { common } from '@kit.AbilityKit';
import { preferences } from '@kit.ArkData';
import { DEFAULT_SERVER, normalizeServer } from './Models';

const SETTINGS_NAME: string = 'ivec_ai_settings';

export interface ShellSettings {
  server: string;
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
    return {
      server: server,
      theme: String(await store.get('theme', 'system')),
      language: String(await store.get('language', 'system')),
      consentAt: Number(await store.get('consent_at', 0))
    };
  }

  static async save(context: common.UIAbilityContext, settings: ShellSettings): Promise<void> {
    const store = await preferences.getPreferences(context, { name: SETTINGS_NAME });
    await store.put('server', settings.server);
    await store.put('theme', settings.theme);
    await store.put('language', settings.language);
    await store.put('consent_at', settings.consentAt);
    await store.flush();
  }
}
