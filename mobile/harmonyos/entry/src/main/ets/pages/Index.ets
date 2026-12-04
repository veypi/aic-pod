import { common, ConfigurationConstant } from '@kit.AbilityKit';
import { HostEventBus } from '../bridge/AicHostBridge';
import { ConsentView } from '../features/ConsentView';
import { LoginView } from '../features/LoginView';
import { OAuthView } from '../features/OAuthView';
import { SettingsView } from '../features/SettingsView';
import { WorkspaceView } from '../features/WorkspaceView';
import { AppSettings, ShellSettings } from '../shared/AppSettings';
import { AuthManager } from '../shared/AuthManager';
import { L10n } from '../shared/L10n';
import { AuthState, DEFAULT_SERVER, displayName } from '../shared/Models';

@Entry
@Component
struct Index {
  private context: common.UIAbilityContext = getContext(this) as common.UIAbilityContext;
  private l10n: L10n = new L10n();
  private auth: AuthManager = new AuthManager(this.context, DEFAULT_SERVER);
  private settings: ShellSettings = {
    server: DEFAULT_SERVER,
    theme: 'system',
    language: 'system',
    consentAt: 0
  };

  @State private ready: boolean = false;
  @State private startupError: string = '';
  @State private consented: boolean = false;
  @State private signedIn: boolean = false;
  @State private requiresLogin: boolean = false;
  @State private showSettings: boolean = false;
  @State private server: string = DEFAULT_SERVER;
  @State private theme: string = 'system';
  @State private language: string = 'system';
  @State private userName: string = '';
  @State private oauthURL: string = '';
  @State private pageError: string = '';

  aboutToAppear(): void {
    this.auth.onState = (state: AuthState): void => {
      this.signedIn = state.signedIn;
      this.userName = displayName(state.user);
      if (state.signedIn) {
        this.requiresLogin = false;
        this.oauthURL = '';
      }
      HostEventBus.emit('auth.changed', JSON.stringify(state));
    };
    this.bootstrap();
  }

  private async bootstrap(): Promise<void> {
    this.startupError = '';
    try {
      this.settings = await AppSettings.load(this.context);
      await this.l10n.load(this.context);
      this.l10n.language = this.settings.language;
      this.applyColorMode(this.settings.theme);
      this.server = this.settings.server;
      this.theme = this.settings.theme;
      this.language = this.settings.language;
      this.consented = this.settings.consentAt > 0;
      await this.auth.switchServer(this.settings.server);
      this.ready = true;
    } catch (error) {
      this.startupError = this.l10n.error(error as Object);
      this.ready = true;
    }
  }

  private async agree(): Promise<void> {
    this.settings.consentAt = Date.now();
    this.consented = true;
    try {
      await AppSettings.save(this.context, this.settings);
    } catch (error) {
      this.consented = false;
      this.settings.consentAt = 0;
      this.pageError = this.l10n.error(error as Object);
    }
  }

  private async switchServer(raw: string): Promise<void> {
    await this.auth.switchServer(raw);
    this.server = this.auth.server;
    this.settings.server = this.auth.server;
    await AppSettings.save(this.context, this.settings);
    this.requiresLogin = !this.auth.state.signedIn;
    this.showSettings = false;
    this.pageError = '';
    HostEventBus.emit('server.changed', JSON.stringify({ 'server': this.server }));
  }

  private savePreferences(theme: string, language: string): void {
    this.theme = theme;
    this.language = language;
    this.settings.theme = theme;
    this.settings.language = language;
    this.l10n.language = language;
    this.applyColorMode(theme);
    AppSettings.save(this.context, this.settings).catch((error: Error): void => {
      this.pageError = error.message;
    });
  }

  private applyColorMode(theme: string): void {
    if (theme === 'dark') {
      this.context.setColorMode(ConfigurationConstant.ColorMode.COLOR_MODE_DARK);
      return;
    }
    if (theme === 'light') {
      this.context.setColorMode(ConfigurationConstant.ColorMode.COLOR_MODE_LIGHT);
      return;
    }
    this.context.setColorMode(ConfigurationConstant.ColorMode.COLOR_MODE_NOT_SET);
  }

  build() {
    Stack() {
      if (!this.ready) {
        Column({ space: 14 }) {
          Image($r('app.media.brand_logo'))
            .width(64)
            .height(64)
          LoadingProgress()
            .width(32)
            .height(32)
        }
        .width('100%')
        .height('100%')
        .justifyContent(FlexAlign.Center)
      } else if (this.startupError.length > 0) {
        Column({ space: 18 }) {
          Text('应用初始化失败')
            .fontSize(22)
            .fontWeight(FontWeight.Medium)
          Text(this.startupError)
            .fontSize(14)
            .fontColor('#666664')
            .textAlign(TextAlign.Center)
          Button(this.l10n.t('common.retry'))
            .width(180)
            .fontColor('#FFFFFF')
            .backgroundColor('#176B57')
            .onClick((): void => {
              this.ready = false;
              this.bootstrap();
            })
        }
        .width('100%')
        .height('100%')
        .padding(30)
        .justifyContent(FlexAlign.Center)
      } else {
        if (this.signedIn && !this.requiresLogin) {
          WorkspaceView({
            auth: this.auth,
            server: this.server,
            onOpenSettings: (): void => {
              this.showSettings = true;
            },
            onOpenLogin: (): void => {
              this.requiresLogin = true;
            },
            onPageError: (message: string): void => {
              this.pageError = message;
            }
          })
        } else {
          LoginView({
            auth: this.auth,
            l10n: this.l10n,
            server: this.server,
            consentAt: this.settings.consentAt,
            onConsent: (): void => {
              this.agree();
            },
            onOpenSettings: (): void => {
              this.showSettings = true;
            },
            onOAuth: (url: string): void => {
              this.oauthURL = url;
            }
          })
        }
      }

      if (this.oauthURL.length > 0) {
        OAuthView({
          url: this.oauthURL,
          server: this.server,
          onCookies: (cookies: string): void => {
            this.auth.adoptCookies(cookies).catch((error: Error): void => {
              this.oauthURL = '';
              this.pageError = error.message;
            });
          },
          onError: (message: string): void => {
            this.oauthURL = '';
            this.pageError = message;
          },
          onCancel: (): void => {
            this.oauthURL = '';
          }
        })
      }

      if (this.showSettings) {
        SettingsView({
          auth: this.auth,
          l10n: this.l10n,
          server: this.server,
          theme: this.theme,
          language: this.language,
          signedIn: this.signedIn,
          userName: this.userName,
          onClose: (): void => {
            this.showSettings = false;
          },
          onServer: async (server: string): Promise<void> => {
            await this.switchServer(server);
          },
          onPreferences: (theme: string, language: string): void => {
            this.savePreferences(theme, language);
          }
        })
      }

      if (this.ready && this.startupError.length === 0 && !this.consented) {
        ConsentView({
          auth: this.auth,
          l10n: this.l10n,
          server: this.server,
          onAgree: (): void => {
            this.agree();
          }
        })
      }

      if (this.pageError.length > 0) {
        Row({ space: 12 }) {
          Text(this.pageError)
            .layoutWeight(1)
            .fontSize(12)
            .fontColor('#7A271A')
            .maxLines(3)
          Button(this.l10n.t('common.close'))
            .height(32)
            .fontSize(12)
            .fontColor('#7A271A')
            .backgroundColor(Color.Transparent)
            .onClick((): void => {
              this.pageError = '';
            })
        }
        .width('92%')
        .constraintSize({ maxWidth: 560 })
        .padding(12)
        .borderRadius(10)
        .backgroundColor('#FEF3F2')
        .position({ x: '4%', y: 12 })
      }
    }
    .width('100%')
    .height('100%')
    .backgroundColor('#F7F7F5')
  }
}
