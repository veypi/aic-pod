import { common, Permissions } from '@kit.AbilityKit';
import { AuthManager } from '../shared/AuthManager';
import { L10n } from '../shared/L10n';
import { AuthConfig, emptyAuthConfig, sitePath } from '../shared/Models';
import {
  CALENDAR_READ_PERMISSION,
  CALENDAR_WRITE_PERMISSION,
  MIC_PERMISSION,
  hasAppPermissions,
  openAppPermissionSettings,
  openExternal,
  requestAppPermissions
} from '../shared/System';

@Component
export struct SettingsView {
  auth?: AuthManager;
  l10n?: L10n;
  server: string = '';
  @Prop theme: string = 'auto';
  @Prop language: string = 'system';
  @Prop @Watch('onRefreshTick') refreshTick: number = 0;
  signedIn: boolean = false;
  userName: string = '';
  history: string[] = [];
  onClose: () => void = (): void => {};
  onServer: (server: string) => Promise<void> = async (_server: string): Promise<void> => {};
  onPreferences: (theme: string, language: string) => void = (_theme: string, _language: string): void => {};

  private context: common.UIAbilityContext = getContext(this) as common.UIAbilityContext;
  @State private serverText: string = '';
  @State private config: AuthConfig = emptyAuthConfig();
  @State private error: string = '';
  @State private busy: boolean = false;
  @State private micGranted: boolean = false;
  @State private calGranted: boolean = false;
  @State private permBusy: boolean = false;
  private autoRequestedPerms: boolean = false;

  aboutToAppear(): void {
    this.serverText = this.server;
    this.loadDocuments();
    this.refreshPermissions();
    this.requestMissingPermsOnce();
  }

  private onRefreshTick(): void {
    this.refreshPermissions();
  }

  private refreshPermissions(): void {
    this.micGranted = hasAppPermissions([MIC_PERMISSION]);
    this.calGranted = hasAppPermissions([CALENDAR_READ_PERMISSION, CALENDAR_WRITE_PERMISSION]);
  }

  private requestMissingPermsOnce(): void {
    if (this.autoRequestedPerms) {
      return;
    }
    this.autoRequestedPerms = true;
    this.requestPerms([MIC_PERMISSION, CALENDAR_READ_PERMISSION, CALENDAR_WRITE_PERMISSION]);
  }

  private async requestPerms(perms: Permissions[]): Promise<void> {
    if (this.permBusy) {
      return;
    }
    this.permBusy = true;
    try {
      await requestAppPermissions(this.context, perms);
    } finally {
      this.permBusy = false;
      this.refreshPermissions();
    }
  }

  private permState(kind: string): boolean {
    return kind === 'mic' ? this.micGranted : this.calGranted;
  }

  @Builder
  PermissionRow(kind: string, titleKey: string, perms: Permissions[]) {
    Row() {
      Text(this.t(titleKey))
        .fontSize(17)
        .fontColor($r('app.color.text_primary'))
      Blank()
      Text(this.t(this.permState(kind) ? 'settings.perm_granted' : 'settings.perm_denied'))
        .fontSize(15)
        .fontColor(this.permState(kind) ? $r('app.color.success') : $r('app.color.text_secondary'))
      if (!this.permState(kind)) {
        Button(this.t('settings.perm_request'))
          .fontSize(13)
          .height(30)
          .margin({ left: 10 })
          .padding({ left: 10, right: 10 })
          .enabled(!this.permBusy)
          .onClick((): void => {
            this.requestPerms(perms);
          })
        Button(this.t('settings.perm_open_settings'))
          .fontSize(13)
          .height(30)
          .margin({ left: 6 })
          .padding({ left: 8, right: 8 })
          .backgroundColor(Color.Transparent)
          .fontColor($r('app.color.ink'))
          .enabled(!this.permBusy)
          .onClick((): void => {
            openAppPermissionSettings(this.context).catch((error: Error): void => {
              this.error = error.message;
            });
          })
      }
    }
    .width('100%')
    .height(52)
    .padding({ left: 14, right: 14 })
  }

  private t(key: string): string {
    // 传入 @Prop language：语言切换时所有文案节点重新求值。
    return this.l10n?.t(key, '', this.language) ?? key;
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
  SectionTitle(titleKey: string) {
    Text(this.t(titleKey))
      .width('100%')
      .fontSize(13)
      .fontColor($r('app.color.text_secondary'))
      .margin({ top: 18, bottom: 8 })
  }

  @Builder
  RowDivider() {
    Divider()
      .strokeWidth(0.5)
      .color($r('app.color.border'))
      .margin({ left: 14 })
  }

  @Builder
  RowText(labelKey: string, value: string) {
    Row() {
      Text(this.t(labelKey))
        .fontSize(17)
        .fontColor($r('app.color.text_primary'))
      Blank()
      Text(value)
        .fontSize(17)
        .fontColor($r('app.color.text_secondary'))
    }
    .width('100%')
    .height(48)
    .padding({ left: 14, right: 14 })
  }

  @Builder
  RowLink(titleKey: string, enabled: boolean, onSelect: () => void) {
    Button() {
      Text(this.t(titleKey))
        .width('100%')
        .textAlign(TextAlign.Start)
        .fontSize(17)
        .fontColor(enabled ? $r('app.color.ink') : $r('app.color.text_secondary'))
    }
    .width('100%')
    .height(48)
    .padding({ left: 14, right: 14 })
    .borderRadius(0)
    .backgroundColor(Color.Transparent)
    .enabled(enabled)
    .onClick(onSelect)
  }

  build() {
    Column() {
      Row() {
        Button() {
          SymbolGlyph($r('sys.symbol.chevron_left'))
            .fontSize(22)
            .fontColor([$r('app.color.ink')])
        }
        .width(40)
        .height(40)
        .padding(0)
        .backgroundColor(Color.Transparent)
        .accessibilityText(this.t('common.close'))
        .onClick(this.onClose)
        Blank()
        Text(this.t('settings.title'))
          .fontSize(17)
          .fontWeight(600)
          .fontColor($r('app.color.text_primary'))
        Blank()
        Row().width(40).height(40)
      }
      .width('100%')
      .height(52)
      .padding({ left: 8, right: 8 })

      Scroll() {
        Column() {
          this.SectionTitle('settings.server')
          Column() {
            Row() {
              Text(this.t('settings.server_address'))
                .fontSize(17)
                .fontColor($r('app.color.text_primary'))
              Blank()
              TextInput({ text: this.serverText, placeholder: 'https://ivec-ai.com' })
                .width(200)
                .height(48)
                .padding(0)
                .fontSize(17)
                .fontColor($r('app.color.text_secondary'))
                .placeholderColor($r('app.color.text_secondary'))
                .textAlign(TextAlign.End)
                .backgroundColor(Color.Transparent)
                .borderRadius(0)
                .border({ width: 0 })
                .onChange((value: string): void => {
                  this.serverText = value;
                })
            }
            .width('100%')
            .height(48)
            .padding({ left: 14, right: 14 })
            ForEach(this.history, (item: string) => {
              this.RowLink(item, !this.busy, (): void => {
                this.serverText = item;
                this.saveServer();
              })
            }, (item: string): string => item)
            this.RowDivider()
            this.RowLink('settings.save_reconnect', !this.busy, (): void => {
              this.saveServer();
            })
            this.RowDivider()
            Row() {
              Text(this.t('settings.connection'))
                .fontSize(17)
                .fontColor($r('app.color.text_primary'))
              Blank()
              Text(this.signedIn ? this.t('settings.connected') : this.t('settings.not_signed_in'))
                .fontSize(17)
                .fontColor(this.signedIn ? $r('app.color.success') : $r('app.color.text_secondary'))
            }
            .width('100%')
            .height(48)
            .padding({ left: 14, right: 14 })
          }
          .width('100%')
          .borderRadius(10)
          .clip(true)
          .backgroundColor($r('app.color.surface'))

          this.SectionTitle('settings.appearance')
          Column() {
            Row() {
              Text(this.t('settings.theme'))
                .fontSize(17)
                .fontColor($r('app.color.text_primary'))
              Blank()
              Select([
                { value: this.t('settings.follow_system') },
                { value: this.t('settings.light') },
                { value: this.t('settings.dark') }
              ])
                .selected(this.themeIndex())
                .value(this.themeTitle())
                .backgroundColor(Color.Transparent)
                .selectedOptionBgColor(Color.Transparent)
                .selectedOptionFontColor($r('app.color.text_secondary'))
                .selectedOptionFont({ size: 17 })
                .optionFont({ size: 17 })
                .onSelect((index: number): void => {
                  const values = ['auto', 'light', 'dark'];
                  this.onPreferences(values[index], this.language);
                })
            }
            .width('100%')
            .height(48)
            .padding({ left: 14, right: 14 })
            this.RowDivider()
            Row() {
              Text(this.t('settings.language'))
                .fontSize(17)
                .fontColor($r('app.color.text_primary'))
              Blank()
              Select([
                { value: this.t('settings.follow_system') },
                { value: this.t('settings.chinese') },
                { value: this.t('settings.english') }
              ])
                .selected(this.languageIndex())
                .value(this.languageTitle())
                .backgroundColor(Color.Transparent)
                .selectedOptionBgColor(Color.Transparent)
                .selectedOptionFontColor($r('app.color.text_secondary'))
                .selectedOptionFont({ size: 17 })
                .optionFont({ size: 17 })
                .onSelect((index: number): void => {
                  const values = ['system', 'zh-CN', 'en-US'];
                  this.onPreferences(this.theme, values[index]);
                })
            }
            .width('100%')
            .height(48)
            .padding({ left: 14, right: 14 })
          }
          .width('100%')
          .borderRadius(10)
          .clip(true)
          .backgroundColor($r('app.color.surface'))

          this.SectionTitle('settings.account')
          Column() {
            Row() {
              Text(this.t('settings.signed_in'))
                .fontSize(17)
                .fontColor($r('app.color.text_primary'))
              Blank()
              Text(this.signedIn ? this.userName : this.t('settings.not_signed_in'))
                .fontSize(17)
                .fontColor($r('app.color.text_secondary'))
            }
            .width('100%')
            .height(48)
            .padding({ left: 14, right: 14 })
            if (this.signedIn) {
              this.RowDivider()
              this.RowLink('settings.sign_out', !this.busy, (): void => {
                this.signOut();
              })
            }
          }
          .width('100%')
          .borderRadius(10)
          .clip(true)
          .backgroundColor($r('app.color.surface'))

          this.SectionTitle('settings.permissions')
          Column() {
            this.PermissionRow('mic', 'settings.perm_microphone', [MIC_PERMISSION])
            this.RowDivider()
            this.PermissionRow('cal', 'settings.perm_calendar', [CALENDAR_READ_PERMISSION, CALENDAR_WRITE_PERMISSION])
            this.RowDivider()
            Text(this.t('settings.perm_hint_mobile'))
              .width('100%')
              .fontSize(12)
              .fontColor($r('app.color.text_secondary'))
              .padding({ left: 14, right: 14, top: 8, bottom: 10 })
          }
          .width('100%')
          .borderRadius(10)
          .clip(true)
          .backgroundColor($r('app.color.surface'))

          this.SectionTitle('settings.privacy')
          Column() {
            if (this.config.privacyURL.length > 0) {
              this.RowLink('settings.privacy_policy', true, (): void => {
                openExternal(this.context, sitePath(this.server, this.config.privacyURL))
                  .catch((error: Error): void => {
                    this.error = error.message;
                  });
              })
            }
            if (this.config.privacyURL.length > 0 && this.config.termsURL.length > 0) {
              this.RowDivider()
            }
            if (this.config.termsURL.length > 0) {
              this.RowLink('settings.terms', true, (): void => {
                openExternal(this.context, sitePath(this.server, this.config.termsURL))
                  .catch((error: Error): void => {
                    this.error = error.message;
                  });
              })
            }
          }
          .width('100%')
          .borderRadius(10)
          .clip(true)
          .backgroundColor($r('app.color.surface'))

          this.SectionTitle('settings.about')
          Column() {
            this.RowText('settings.version', '0.1.0 (1000000)')
            this.RowDivider()
            this.RowText('settings.license', 'MIT')
            this.RowDivider()
            this.RowLink('settings.open_source', true, (): void => {
              openExternal(this.context, 'https://github.com/veypi/aic-pod')
                .catch((error: Error): void => {
                  this.error = error.message;
                });
            })
          }
          .width('100%')
          .borderRadius(10)
          .clip(true)
          .backgroundColor($r('app.color.surface'))

          if (this.error.length > 0) {
            Text(this.error)
              .width('100%')
              .fontSize(13)
              .fontColor($r('app.color.danger'))
              .margin({ top: 16 })
          }
        }
        .width('100%')
        .padding({ left: 16, right: 16, bottom: 36 })
      }
      .layoutWeight(1)
      .width('100%')
    }
    .width('100%')
    .height('100%')
    .backgroundColor($r('app.color.grouped_bg'))
  }
}
