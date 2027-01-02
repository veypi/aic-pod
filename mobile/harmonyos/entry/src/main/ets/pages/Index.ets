import { common, ConfigurationConstant } from '@kit.AbilityKit';
import { window } from '@kit.ArkUI';
import { HostEventBus } from '../bridge/AicHostBridge';
import { MobileHostController, MobileHostForegroundBus } from '../bridge/MobileHostController';
import { LoginView } from '../features/LoginView';
import { OAuthView } from '../features/OAuthView';
import { SettingsView } from '../features/SettingsView';
import { WorkspaceView } from '../features/WorkspaceView';
import { AppSettings, ShellSettings } from '../shared/AppSettings';
import { tabSessionBootstrapJSON } from '../shared/TabSession';
import { TabSessionStore } from '../shared/TabSessionStore';
import { AuthManager } from '../shared/AuthManager';
import { L10n } from '../shared/L10n';
import {
  AuthState,
  DEFAULT_SERVER,
  displayName,
  normalizeServer,
  rememberServer,
  WORKSPACE_PATH
} from '../shared/Models';
import { applySystemBars } from '../shared/System';
import {
  ShellPreferences,
  nextPreferences,
  preferenceChanged
} from '../shared/Preferences';

@Entry
@Component
struct Index {
  private context: common.UIAbilityContext = getContext(this) as common.UIAbilityContext;
  private l10n: L10n = new L10n();
  private auth: AuthManager = new AuthManager(this.context, DEFAULT_SERVER);
  private mobileHost: MobileHostController = new MobileHostController(this.context, this.auth);
  private settings: ShellSettings = {
    server: DEFAULT_SERVER,
    servers: [DEFAULT_SERVER],
    theme: 'auto',
    language: 'system',
    consentAt: 0
  };

  @State private ready: boolean = false;
  @State private startupError: string = '';
  @State private workspacePath: string = WORKSPACE_PATH;
  @State private sessionBootstrap: string = 'null';
  @State private workspaceOpened: boolean = false;
  @State private signedIn: boolean = false;
  @State private requiresLogin: boolean = false;
  @State private showSettings: boolean = false;
  @State private server: string = DEFAULT_SERVER;
  @State private theme: string = 'auto';
  @State private language: string = 'system';
  @State private userName: string = '';
  @State private oauthURL: string = '';
  @State private pageError: string = '';
  // 全屏后系统不做内容避让，显式用 avoidArea padding，并监听变化。
  @State private avoidTop: number = 0;
  @State private avoidBottom: number = 0;
  @State private foregroundTick: number = 0;
  private win: window.Window | null = null;

  aboutToAppear(): void {
    this.auth.onState = (state: AuthState): void => {
      if (!state.signedIn) {
        this.workspaceOpened = false;
      }
      this.signedIn = state.signedIn;
      this.userName = displayName(state.user);
      if (state.signedIn) {
        this.requiresLogin = false;
        this.oauthURL = '';
      }
      HostEventBus.emit('auth.changed', JSON.stringify(state));
      this.syncMobileHost();
    };
    MobileHostForegroundBus.listener = (foreground: boolean): void => {
      this.mobileHost.setForeground(foreground);
      if (foreground) {
        this.foregroundTick++;
      }
    };
    this.initAvoidArea();
    this.bootstrap();
  }

  onPageShow(): void {
    this.foregroundTick++;
    this.mobileHost.setForeground(true);
    if (!this.ready) {
      return;
    }
    this.auth.resume().catch((error: Error): void => {
      if (this.auth.state.signedIn) {
        this.startupError = this.l10n.error(error as Object);
      } else {
        this.startupError = '';
        this.requiresLogin = true;
      }
    }).finally((): void => {
      this.syncMobileHost();
    });
  }

  private syncMobileHost(): void {
    const user = this.auth.state.user;
    this.mobileHost.syncAuthState(this.ready, this.auth.state.signedIn, this.auth.server,
      user === null ? '' : user.id);
  }

  aboutToDisappear(): void {
    if (this.win !== null) {
      this.win.off('avoidAreaChange', this.onAvoidAreaChange);
      this.win = null;
    }
  }

  private onAvoidAreaChange = (): void => {
    this.refreshAvoidArea();
  };

  private initAvoidArea(): void {
    window.getLastWindow(this.context)
      .then((win: window.Window): void => {
        this.win = win;
        this.refreshAvoidArea();
        win.on('avoidAreaChange', this.onAvoidAreaChange);
      })
      .catch((error: Error): void => {
        console.error(`ivec.ai avoid area init failed: ${error.message}`);
      });
  }

  private refreshAvoidArea(): void {
    if (this.win === null) {
      return;
    }
    try {
      const system = this.win.getWindowAvoidArea(window.AvoidAreaType.TYPE_SYSTEM);
      this.avoidTop = px2vp(system.topRect.height);
      const indicator = this.win.getWindowAvoidArea(window.AvoidAreaType.TYPE_NAVIGATION_INDICATOR);
      this.avoidBottom = px2vp(indicator.bottomRect.height);
    } catch (error) {
      console.error(`ivec.ai avoid area read failed: ${String(error)}`);
    }
  }

  // 全屏背景随当前页面：设置灰，其余品牌底。
  // 工作区网页主背景 = 平台 --bg-color（浅 #f1f8ff / 深 #000000），与 brand_bg 一致，
  // 因此状态栏/导航条区域与 Web 内容始终同色。
  private pageBackground(): Resource {
    if (this.showSettings) {
      return $r('app.color.grouped_bg');
    }
    return $r('app.color.brand_bg');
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
      await this.auth.switchServer(this.settings.server);
      await this.restoreTabSessionTarget();
      this.ready = true;
    } catch (error) {
      if (this.auth.state.signedIn) {
        this.startupError = this.l10n.error(error as Object);
      } else {
        // refresh 明确返回 401：清档后回原生登录页，不显示成网络初始化失败。
        this.startupError = '';
        this.requiresLogin = true;
      }
      this.ready = true;
    }
    this.syncMobileHost();
  }

  private async agree(): Promise<void> {
    this.settings.consentAt = Date.now();
    try {
      await AppSettings.save(this.context, this.settings);
    } catch (error) {
      this.settings.consentAt = 0;
      this.pageError = this.l10n.error(error as Object);
    }
  }

  private async restoreTabSessionTarget(): Promise<void> {
    const user = this.auth.state.user;
    const uid = user === null ? '' : user.id;
    const record = await TabSessionStore.load(this.context, this.server, uid);
    this.workspacePath = record !== null ? record.url : WORKSPACE_PATH;
    this.sessionBootstrap = tabSessionBootstrapJSON(record);
  }

  private retryForegroundSession(): void {
    this.startupError = '';
    this.auth.resume().catch((error: Error): void => {
      if (this.auth.state.signedIn) {
        this.startupError = this.l10n.error(error as Object);
      }
    });
  }

  private async switchServer(raw: string): Promise<void> {
    const next = normalizeServer(raw); // 非法地址留在设置页报错，不进入工作区恢复流程。
    this.ready = false;
    this.workspaceOpened = false;
    let failure: Error | null = null;
    try {
      await this.auth.switchServer(next);
    } catch (error) {
      failure = error as Error;
    }
    // 即使目标服务器暂时不可达，也必须把 UI / 存档切到同一服务器，随后显示原生重试页。
    this.server = this.auth.server;
    await this.restoreTabSessionTarget();
    this.ready = true;
    this.settings.server = this.auth.server;
    this.settings.servers = rememberServer(this.auth.server, this.settings.servers);
    await AppSettings.save(this.context, this.settings);
    this.requiresLogin = !this.auth.state.signedIn;
    this.startupError = failure !== null && this.auth.state.signedIn ? this.l10n.error(failure) : '';
    this.showSettings = false;
    this.pageError = '';
    HostEventBus.emit('server.changed', JSON.stringify({ 'server': this.server }));
    this.syncMobileHost();
  }

  private preferences(): ShellPreferences {
    return { theme: this.theme, locale: this.language };
  }

  // 工作区加载失败时的退出登录：服务器不可达，不等服务端吊销，直接清本机登录态回登录页。
  private signOut(): void {
    this.workspaceOpened = false;
    this.auth.signOutLocally()
      .then((): void => {
        this.requiresLogin = true;
        this.pageError = '';
      })
      .catch((error: Error): void => {
        this.pageError = this.l10n.error(error as Object);
      });
  }

  // 偏好落库成功后才改状态、刷新原生界面并广播；失败只报错，不假装成功。
  private async applyPreferences(next: ShellPreferences): Promise<void> {
    const current = this.preferences();
    if (current.theme === next.theme && current.locale === next.locale) {
      return;
    }
    const updated: ShellSettings = {
      server: this.settings.server,
      servers: this.settings.servers,
      theme: next.theme,
      language: next.locale,
      consentAt: this.settings.consentAt
    };
    await AppSettings.save(this.context, updated);
    this.settings = updated;
    this.theme = updated.theme;
    this.language = updated.language;
    this.l10n.language = updated.language;
    this.applyColorMode(updated.theme);
    const snapshot: ShellPreferences = { theme: updated.theme, locale: updated.language };
    HostEventBus.applyPreferences(JSON.stringify(snapshot));
    if (current.theme !== updated.theme) {
      HostEventBus.emit('theme.changed', JSON.stringify({ 'value': updated.theme }));
    }
    if (current.locale !== next.locale) {
      HostEventBus.emit('locale.changed', JSON.stringify({ 'value': updated.language }));
    }
  }

  // 原生设置页入口。
  private savePreferences(theme: string, language: string): void {
    this.applyPreferences({ theme: theme, locale: language })
      .catch((error: Error): void => {
        this.pageError = error.message;
      });
  }

  // 网页桥入口：网页写的值与原生设置页完全等价。
  private async setPreference(kind: string, value: string): Promise<string> {
    const current = this.preferences();
    if (!preferenceChanged(current, kind, value)) {
      return value;
    }
    const next = nextPreferences(current, kind, value);
    await this.applyPreferences(next);
    if (kind === 'theme') {
      return next.theme;
    }
    return next.locale;
  }

  private applyColorMode(theme: string): void {
    if (theme === 'dark') {
      this.context.setColorMode(ConfigurationConstant.ColorMode.COLOR_MODE_DARK);
    } else if (theme === 'light') {
      this.context.setColorMode(ConfigurationConstant.ColorMode.COLOR_MODE_LIGHT);
    } else {
      this.context.setColorMode(ConfigurationConstant.ColorMode.COLOR_MODE_NOT_SET);
    }
    applySystemBars(this.context, theme).catch((error: Error): void => {
      console.error(`ivec.ai system bars failed: ${error.message}`);
    });
  }

  @Builder
  StartupErrorPanel() {
    Column({ space: 18 }) {
      Text(this.l10n.t('app.init_failed'))
        .fontSize(22)
        .fontWeight(FontWeight.Medium)
      Text(this.startupError)
        .fontSize(14)
        .fontColor($r('app.color.text_secondary'))
        .textAlign(TextAlign.Center)
      Button(this.l10n.t('common.retry'))
        .width(180)
        .height(44)
        .borderRadius(10)
        .fontColor($r('app.color.on_ink'))
        .backgroundColor($r('app.color.ink'))
        .onClick((): void => {
          if (this.workspaceOpened && this.signedIn && !this.requiresLogin) {
            this.retryForegroundSession();
          } else {
            this.workspaceOpened = false;
            this.ready = false;
            this.bootstrap();
          }
        })
    }
    .width('100%')
    .height('100%')
    .padding(30)
    .justifyContent(FlexAlign.Center)
    .backgroundColor($r('app.color.brand_bg'))
  }

  build() {
    Stack() {
      Column()
        .width('100%')
        .height('100%')
        .backgroundColor(this.pageBackground())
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
      } else if (this.startupError.length > 0 && !this.workspaceOpened) {
        // 冷启动首次恢复尚未成功：工作区还没挂载，显示原生重试门控。
        this.StartupErrorPanel()
      } else {
        if (this.signedIn && !this.requiresLogin) {
          Stack() {
            WorkspaceView({
              auth: this.auth,
              server: this.server,
              workspacePath: this.workspacePath,
              sessionBootstrap: this.sessionBootstrap,
              l10n: this.l10n,
              theme: this.theme,
              locale: this.language,
              onOpenSettings: (): void => {
                this.showSettings = true;
              },
              onOpenLogin: (): void => {
                this.workspaceOpened = false;
                this.requiresLogin = true;
              },
              onSignOut: (): void => {
                this.signOut();
              },
              onPageError: (message: string): void => {
                this.pageError = message;
              },
              onPreference: (kind: string, value: string): Promise<string> => {
                return this.setPreference(kind, value);
              }
            })
          }
          .width('100%')
          .height('100%')
          .onAppear((): void => {
            this.workspaceOpened = true;
          })
        } else {
          LoginView({
            auth: this.auth,
            l10n: this.l10n,
            language: this.language,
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
        if (this.startupError.length > 0) {
          // 工作区已打开后的前台恢复失败：只叠提示，不拆下面的 Web。
          this.StartupErrorPanel()
        }
      }

      if (this.oauthURL.length > 0) {
        OAuthView({
          url: this.oauthURL,
          server: this.server,
          l10n: this.l10n,
          language: this.language,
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
          refreshTick: this.foregroundTick,
          signedIn: this.signedIn,
          userName: this.userName,
          history: this.settings.servers,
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

      if (this.pageError.length > 0) {
        Row({ space: 12 }) {
          Text(this.pageError)
            .layoutWeight(1)
            .fontSize(12)
            .fontColor($r('app.color.error_text'))
            .maxLines(3)
          Button(this.l10n.t('common.close'))
            .height(32)
            .fontSize(12)
            .fontColor($r('app.color.error_text'))
            .backgroundColor(Color.Transparent)
            .onClick((): void => {
              this.pageError = '';
            })
        }
        .width('92%')
        .constraintSize({ maxWidth: 560 })
        .padding(12)
        .borderRadius(10)
        .backgroundColor($r('app.color.error_bg'))
        .position({ x: '4%', y: 12 })
      }
      }
      .width('100%')
      .height('100%')
      .padding({ top: this.avoidTop, bottom: this.avoidBottom })

      // 独立隐藏 ArkWeb：跑移动端 JS Host（mobile_host.html），与工作区 WebView 完全分开。
      // 不用 visibility(None)（会导致 ArkWeb 不初始化 surface）；1x1 负坐标 + 透明 + 不响应触摸保证存活且不可见不挡事件。
      Web({ src: $rawfile('mobile_host.html'), controller: this.mobileHost.controller })
        .javaScriptAccess(true)
        .domStorageAccess(false)
        .fileAccess(false)
        .javaScriptProxy({
          object: this.mobileHost.proxyObject,
          name: 'aicMobileHostBridge',
          methodList: ['post'],
          asyncMethodList: [],
          controller: this.mobileHost.controller
        })
        .onPageEnd((): void => {
          this.mobileHost.onPageEnd();
        })
        .width(1)
        .height(1)
        .position({ x: -20, y: -20 })
        .opacity(0)
        .hitTestBehavior(HitTestMode.None)

    }
    .width('100%')
    .height('100%')
  }
}
