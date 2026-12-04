import { common } from '@kit.AbilityKit';
import { AuthManager } from '../shared/AuthManager';
import { L10n } from '../shared/L10n';
import { AuthConfig, emptyAuthConfig, sitePath } from '../shared/Models';
import { openExternal } from '../shared/System';

@Component
export struct SettingsView {
  auth?: AuthManager;
  l10n?: L10n;
  server: string = '';
  theme: string = 'system';
  language: string = 'system';
  signedIn: boolean = false;
  userName: string = '';
  onClose: () => void = (): void => {};
  onServer: (server: string) => Promise<void> = async (_server: string): Promise<void> => {};
  onPreferences: (theme: string, language: string) => void = (_theme: string, _language: string): void => {};

  private context: common.UIAbilityContext = getContext(this) as common.UIAbilityContext;
  @State private serverText: string = '';
  @State private config: AuthConfig = emptyAuthConfig();
  @State private error: string = '';
  @State private busy: boolean = false;

  aboutToAppear(): void {
    this.serverText = this.server;
    this.loadDocuments();
  }

  private t(key: string): string {
    return this.l10n?.t(key) ?? key;
  }

  private async loadDocuments(): Promise<void> {
    if (this.auth === undefined) {
      return;
    }
    try {
      this.config = await this.auth.fetchAuthConfig();
    } catch (_) {
      this.config = emptyAuthConfig();
    }
  }

  private themeIndex(): number {
    if (this.theme === 'light') {
      return 1;
    }
    if (this.theme === 'dark') {
      return 2;
    }
    return 0;
  }

  private themeTitle(): string {
    if (this.theme === 'light') {
      return this.t('settings.light');
    }
    if (this.theme === 'dark') {
      return this.t('settings.dark');
    }
    return this.t('settings.follow_system');
  }

  private languageIndex(): number {
    if (this.language === 'zh-CN') {
      return 1;
    }
    if (this.language === 'en-US') {
      return 2;
    }
    return 0;
  }

  private languageTitle(): string {
    if (this.language === 'zh-CN') {
      return this.t('settings.chinese');
    }
    if (this.language === 'en-US') {
      return this.t('settings.english');
    }
    return this.t('settings.follow_system');
  }

  private async saveServer(): Promise<void> {
    this.busy = true;
    this.error = '';
    try {
      await this.onServer(this.serverText);
    } catch (error) {
      this.error = this.l10n?.error(error as Object) ?? String(error);
    } finally {
      this.busy = false;
    }
  }

  private async signOut(): Promise<void> {
    if (this.auth === undefined) {
      return;
    }
    this.busy = true;
    try {
      await this.auth.signOut();
      this.onClose();
    } catch (error) {
      this.error = this.l10n?.error(error as Object) ?? String(error);
    } finally {
      this.busy = false;
    }
  }

  @Builder
  SectionTitle(title: string) {
    Text(title)
      .width('100%')
      .fontSize(13)
      .fontColor('#666664')
      .margin({ top: 18, bottom: 8 })
  }

  @Builder
  RowText(label: string, value: string) {
    Row() {
      Text(label)
        .fontSize(15)
        .fontColor('#242422')
      Blank()
      Text(value)
        .fontSize(14)
        .fontColor('#666664')
    }
    .width('100%')
    .height(46)
  }

  build() {
    Column() {
      Row() {
        Button('‹')
          .width(42)
          .height(42)
          .fontSize(30)
          .fontColor('#242422')
          .backgroundColor(Color.Transparent)
          .accessibilityText(this.t('common.close'))
          .onClick(this.onClose)
        Text(this.t('settings.title'))
          .fontSize(20)
          .fontWeight(FontWeight.Medium)
          .fontColor('#242422')
        Blank()
      }
      .width('100%')
      .height(58)
      .padding({ left: 10, right: 20 })

      Scroll() {
        Column() {
          this.SectionTitle(this.t('settings.server'))
          Column({ space: 8 }) {
            Text(this.t('settings.server_address'))
              .width('100%')
              .fontSize(14)
              .fontColor('#242422')
            TextInput({ text: this.serverText, placeholder: 'https://ivec-ai.com' })
              .width('100%')
              .height(44)
              .backgroundColor('#FFFFFF')
              .border({ width: 1, color: '#DEDEDA' })
              .borderRadius(8)
              .onChange((value: string): void => {
                this.serverText = value;
              })
            Button(this.t('settings.save_reconnect'))
              .width('100%')
              .height(42)
              .fontColor('#FFFFFF')
              .backgroundColor('#176B57')
              .enabled(!this.busy)
              .onClick((): void => {
                this.saveServer();
              })
            this.RowText(this.t('settings.connection'),
              this.signedIn ? this.t('settings.connected') : this.t('settings.not_signed_in'))
          }
          .width('100%')
          .padding(14)
          .borderRadius(12)
          .backgroundColor('#FFFFFF')

          this.SectionTitle(this.t('settings.appearance'))
          Column({ space: 8 }) {
            Row() {
              Text(this.t('settings.theme'))
                .fontSize(15)
              Blank()
              Select([
                { value: this.t('settings.follow_system') },
                { value: this.t('settings.light') },
                { value: this.t('settings.dark') }
              ])
                .selected(this.themeIndex())
                .value(this.themeTitle())
                .onSelect((index: number): void => {
                  const values = ['system', 'light', 'dark'];
                  this.theme = values[index];
                  this.onPreferences(this.theme, this.language);
                })
            }
            .width('100%')
            .height(46)
            Row() {
              Text(this.t('settings.language'))
                .fontSize(15)
              Blank()
              Select([
                { value: this.t('settings.follow_system') },
                { value: this.t('settings.chinese') },
                { value: this.t('settings.english') }
              ])
                .selected(this.languageIndex())
                .value(this.languageTitle())
                .onSelect((index: number): void => {
                  const values = ['system', 'zh-CN', 'en-US'];
                  this.language = values[index];
                  this.onPreferences(this.theme, this.language);
                })
            }
            .width('100%')
            .height(46)
          }
          .width('100%')
          .padding(14)
          .borderRadius(12)
          .backgroundColor('#FFFFFF')

          this.SectionTitle(this.t('settings.account'))
          Column() {
            this.RowText(this.t('settings.signed_in'),
              this.signedIn ? this.userName : this.t('settings.not_signed_in'))
            if (this.signedIn) {
              Button(this.t('settings.sign_out'))
                .width('100%')
                .height(42)
                .fontColor('#B42318')
                .backgroundColor('#F9E7E4')
                .enabled(!this.busy)
                .onClick((): void => {
                  this.signOut();
                })
            }
          }
          .width('100%')
          .padding(14)
          .borderRadius(12)
          .backgroundColor('#FFFFFF')

          this.SectionTitle(this.t('settings.privacy'))
          Column({ space: 4 }) {
            if (this.config.privacyURL.length > 0) {
              Button(this.t('settings.privacy_policy'))
                .width('100%')
                .fontColor('#242422')
                .backgroundColor(Color.Transparent)
                .onClick((): void => {
                  openExternal(this.context, sitePath(this.server, this.config.privacyURL))
                    .catch((error: Error): void => {
                      this.error = error.message;
                    });
                })
            }
            if (this.config.termsURL.length > 0) {
              Button(this.t('settings.terms'))
                .width('100%')
                .fontColor('#242422')
                .backgroundColor(Color.Transparent)
                .onClick((): void => {
                  openExternal(this.context, sitePath(this.server, this.config.termsURL))
                    .catch((error: Error): void => {
                      this.error = error.message;
                    });
                })
            }
          }
          .width('100%')
          .padding(14)
          .borderRadius(12)
          .backgroundColor('#FFFFFF')

          this.SectionTitle(this.t('settings.about'))
          Column() {
            this.RowText(this.t('settings.version'), '0.1.0 (1000000)')
            this.RowText(this.t('settings.license'), 'MIT')
            Button(this.t('settings.open_source'))
              .width('100%')
              .fontColor('#176B57')
              .backgroundColor(Color.Transparent)
              .onClick((): void => {
                openExternal(this.context, 'https://github.com/veypi/aic-pod')
                  .catch((error: Error): void => {
                    this.error = error.message;
                  });
              })
          }
          .width('100%')
          .padding(14)
          .borderRadius(12)
          .backgroundColor('#FFFFFF')

          if (this.error.length > 0) {
            Text(this.error)
              .width('100%')
              .fontSize(13)
              .fontColor('#B42318')
              .margin({ top: 16 })
          }
        }
        .width('100%')
        .padding({ left: 18, right: 18, bottom: 36 })
      }
      .layoutWeight(1)
      .width('100%')
    }
    .width('100%')
    .height('100%')
    .backgroundColor('#F7F7F5')
  }
}
