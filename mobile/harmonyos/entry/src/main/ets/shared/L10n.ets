import { common } from '@kit.AbilityKit';
import { preferences } from '@kit.ArkData';
import { i18n } from '@kit.LocalizationKit';
import { util } from '@kit.ArkTS';
import { AuthError } from './Errors';

const SETTINGS_NAME: string = 'ivec_ai_settings';

export class L10n {
  language: string = 'system';
  private table: Record<string, Record<string, string>> = {};

  async load(context: common.UIAbilityContext): Promise<void> {
    const data = await context.resourceManager.getRawFileContent('l10n.json');
    const raw = util.TextDecoder.create('utf-8').decodeToString(data);
    this.table = JSON.parse(raw) as Record<string, Record<string, string>>;
    const store = await preferences.getPreferences(context, { name: SETTINGS_NAME });
    this.language = String(await store.get('language', 'system'));
  }

  resolvedLanguage(): string {
    if (this.language === 'zh-CN' || this.language === 'en-US') {
      return this.language;
    }
    return i18n.System.getSystemLanguage().toLowerCase().startsWith('zh') ? 'zh-CN' : 'en-US';
  }

  // override：视图传入自己的 @Prop language，既指定语言也让文案节点建立响应式依赖。
  t(key: string, argument: string = '', override: string = ''): string {
    const language = override === 'zh-CN' || override === 'en-US' ? override : this.resolvedLanguage();
    let value = this.table[language]?.[key] ?? this.table['zh-CN']?.[key] ?? key;
    if (argument.length > 0) {
      value = value.replace(/%@/g, argument);
    }
    return value;
  }

  error(error: Object): string {
    if (error instanceof AuthError && error.businessCode > 0) {
      const detail = error.message.length > 0 ? ` (${error.message})` : '';
      const translated = this.t(`error.${error.businessCode}`);
      if (!translated.startsWith('error.')) {
        return translated + detail;
      }
      // 未收录的业务码：通用错误文案 + 原始码，便于排障。
      return `${this.t('error.unknown')} (${error.businessCode})${detail}`;
    }
    if (error instanceof Error && error.message.length > 0) {
      return error.message;
    }
    return this.t('error.unknown');
  }
}
