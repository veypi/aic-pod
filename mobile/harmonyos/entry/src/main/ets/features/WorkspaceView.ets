import { common } from '@kit.AbilityKit';
import { webview } from '@kit.ArkWeb';
import { AicHostBridge, HostEventBus } from '../bridge/AicHostBridge';
import { AuthManager } from '../shared/AuthManager';
import { sameOrigin, sitePath, WORKSPACE_PATH } from '../shared/Models';
import { ShellPreferences, PreferencesHost } from '../shared/Preferences';
import { openExternal } from '../shared/System';
import { L10n } from '../shared/L10n';

// 加载超时：到这个时间还没加载完，就按「连不上服务器」处理，不让遮罩永久挂着。
const LOAD_TIMEOUT_MS: number = 20000;

@Component
export struct WorkspaceView {
  auth?: AuthManager;
  server: string = '';
  l10n?: L10n;
  @Prop theme: string = 'auto';
  @Prop locale: string = 'system';
  onOpenSettings: () => void = (): void => {};
  onOpenLogin: () => void = (): void => {};
  // 回到原生登录页（加载失败面板的出口）。
  onSignOut: () => void = (): void => {};
  onPageError: (message: string) => void = (_message: string): void => {};
  onPreference: (kind: string, value: string) => Promise<string> = async (_kind: string, _value: string): Promise<string> => {
    throw new Error('原生偏好设置不可用。');
  };

  private controller: webview.WebviewController = new webview.WebviewController();
  private bridge: AicHostBridge = new AicHostBridge(this.controller);
  private context: common.UIAbilityContext = getContext(this) as common.UIAbilityContext;
  private loadTimer: number = -1;
  @State private loaded: boolean = false;
  @State private loadError: string = '';

  private t(key: string): string {
    return this.l10n?.t(key, '', this.locale) ?? key;
  }

  aboutToAppear(): void {
    const host: PreferencesHost = {
      preferences: (): ShellPreferences => ({ theme: this.theme, locale: this.locale }),
      setPreference: (kind: string, value: string): Promise<string> => this.onPreference(kind, value)
    };
    this.bridge.configure(this.auth ?? null, this.server, host);
    this.bridge.onOpenSettings = this.onOpenSettings;
    this.bridge.onOpenLogin = this.onOpenLogin;
    this.bridge.onPageError = this.onPageError;
    HostEventBus.emit = (event: string, payload: string): void => {
      this.controller.runJavaScript(`window.__aicHostEmit(${JSON.stringify(event)}, ${payload})`)
        .catch((): void => {});
    };
    HostEventBus.applyPreferences = (preferences: string): void => {
      this.controller.runJavaScript(`window.__aicHostApplyPreferences(${preferences})`)
        .catch((): void => {});
    };
    this.beginLoading();
  }

  aboutToDisappear(): void {
    this.clearLoadTimer();
    HostEventBus.emit = (_event: string, _payload: string): void => {};
    HostEventBus.applyPreferences = (_preferences: string): void => {};
    try {
      this.controller.deleteJavaScriptRegister('aicHostNative');
    } catch (_) {
    }
  }

  // 进入加载态并重启超时计时；任何一次加载结束都清掉它。
  private beginLoading(): void {
    this.loaded = false;
    this.loadError = '';
    this.clearLoadTimer();
    this.loadTimer = setTimeout((): void => {
      this.loadTimer = -1;
      this.loadError = this.t('native.network_error');
      this.loaded = true;
    }, LOAD_TIMEOUT_MS);
  }

  private clearLoadTimer(): void {
    if (this.loadTimer !== -1) {
      clearTimeout(this.loadTimer);
      this.loadTimer = -1;
    }
  }

  // 重试：重新加载工作区地址（失败页本身没有可刷新的内容）。
  private retry(): void {
    this.beginLoading();
    this.controller.loadUrl(sitePath(this.server, WORKSPACE_PATH));
  }

  build() {
    Stack() {
      Web({
        src: sitePath(this.server, WORKSPACE_PATH),
        controller: this.controller
      })
        .javaScriptAccess(true)
        .domStorageAccess(true)
        .fileAccess(false)
        // 文档开始就注入：网页首帧读到的是设备当前偏好快照，不依赖页面加载完成后的补注。
        // 文档开始注入只匹配当前受信任平台 origin；其它页面不获得 aicHost。
        .javaScriptOnDocumentStart([{ script: this.bridge.script(), scriptRules: [sitePath(this.server, '*')] }])
        .javaScriptProxy({
          object: this.bridge,
          name: 'aicHostNative',
          methodList: ['post'],
          asyncMethodList: [],
          controller: this.controller,
          permission: this.bridge.permission(this.server)
        })
        .onPageBegin((event) => {
          this.beginLoading();
          if (sameOrigin(event.url, this.server)) {
            this.controller.runJavaScript(this.bridge.script()).catch((): void => {});
          }
        })
        .onPageEnd((event) => {
          this.clearLoadTimer();
          this.loaded = true;
          if (sameOrigin(event.url, this.server)) {
            this.controller.runJavaScript(this.bridge.script()).catch((): void => {});
          }
        })
        .onOverrideUrlLoading((request) => {
          if (!request.isMainFrame()) {
            return false;
          }
          const url = request.getRequestUrl();
          if (sameOrigin(url, this.server)) {
            return false;
          }
          openExternal(this.context, url).catch((error: Error): void => {
            this.onPageError(error.message);
          });
          return true;
        })
        .onErrorReceive((event) => {
          if (event.request.isMainFrame()) {
            this.clearLoadTimer();
            this.loadError = event.error.getErrorInfo();
            this.loaded = true;
          }
        })
        .width('100%')
        .height('100%')
        // 网页首帧绘制前不露白：底色与平台 --bg-color 一致。
        .backgroundColor($r('app.color.brand_bg'))

      // 加载中：遮罩上留设置入口，不让用户在没有网页菜单时无路可走。
      if (!this.loaded) {
        Column({ space: 12 }) {
          LoadingProgress()
            .width(36)
            .height(36)
            .color($r('app.color.ink'))
          Text(this.t('workspace.loading'))
            .fontSize(14)
            .fontColor($r('app.color.text_secondary'))
          Button(this.t('workspace.settings'))
            .height(36)
            .fontSize(14)
            .fontColor($r('app.color.text_secondary'))
            .backgroundColor(Color.Transparent)
            .onClick(this.onOpenSettings)
        }
        .width('100%')
        .height('100%')
        .justifyContent(FlexAlign.Center)
        .backgroundColor($r('app.color.brand_bg'))
      }
      // 加载失败：重试为主操作，设置与退出登录为出口。
      if (this.loadError.length > 0) {
        Column({ space: 8 }) {
          Text(this.t('workspace.load_failed'))
            .fontSize(20)
            .fontWeight(600)
            .fontColor($r('app.color.text_primary'))
          Text(this.loadError)
            .fontSize(13)
            .fontColor($r('app.color.text_secondary'))
            .textAlign(TextAlign.Center)
          Button(this.t('common.retry'))
            .width(180)
            .height(44)
            .borderRadius(10)
            .fontSize(14)
            .fontColor($r('app.color.on_ink'))
            .backgroundColor($r('app.color.ink'))
            .margin({ top: 8 })
            .onClick((): void => {
              this.retry();
            })
          Button(this.t('workspace.settings'))
            .height(36)
            .fontSize(14)
            .fontColor($r('app.color.text_secondary'))
            .backgroundColor(Color.Transparent)
            .onClick(this.onOpenSettings)
          Button(this.t('settings.sign_out'))
            .height(36)
            .fontSize(14)
            .fontColor($r('app.color.text_secondary'))
            .backgroundColor(Color.Transparent)
            .onClick(this.onSignOut)
        }
        .padding(28)
        .width('100%')
        .height('100%')
        .justifyContent(FlexAlign.Center)
        .backgroundColor($r('app.color.brand_bg'))
      }
    }
    .width('100%')
    .height('100%')
    .backgroundColor($r('app.color.brand_bg'))
  }
}
