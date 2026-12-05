import { common } from '@kit.AbilityKit';
import { webview } from '@kit.ArkWeb';
import { AicHostBridge, HostEventBus } from '../bridge/AicHostBridge';
import { AuthManager } from '../shared/AuthManager';
import { sameOrigin, sitePath, WORKSPACE_PATH } from '../shared/Models';
import { ShellPreferences, PreferencesHost } from '../shared/Preferences';
import { openExternal } from '../shared/System';
import { L10n } from '../shared/L10n';

@Component
export struct WorkspaceView {
  auth?: AuthManager;
  server: string = '';
  l10n?: L10n;
  @Prop theme: string = 'auto';
  @Prop locale: string = 'system';
  onOpenSettings: () => void = (): void => {};
  onOpenLogin: () => void = (): void => {};
  onPageError: (message: string) => void = (_message: string): void => {};
  onPreference: (kind: string, value: string) => Promise<string> = async (_kind: string, _value: string): Promise<string> => {
    throw new Error('原生偏好设置不可用。');
  };

  private controller: webview.WebviewController = new webview.WebviewController();
  private bridge: AicHostBridge = new AicHostBridge(this.controller);
  private context: common.UIAbilityContext = getContext(this) as common.UIAbilityContext;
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
  }

  aboutToDisappear(): void {
    HostEventBus.emit = (_event: string, _payload: string): void => {};
    HostEventBus.applyPreferences = (_preferences: string): void => {};
    try {
      this.controller.deleteJavaScriptRegister('aicHostNative');
    } catch (_) {
    }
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
          this.loaded = false;
          this.loadError = '';
          if (sameOrigin(event.url, this.server)) {
            this.controller.runJavaScript(this.bridge.script()).catch((): void => {});
          }
        })
        .onPageEnd((event) => {
          if (sameOrigin(event.url, this.server)) {
            this.controller.runJavaScript(this.bridge.script()).catch((): void => {});
            this.loaded = true;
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
            this.loadError = event.error.getErrorInfo();
            this.loaded = true;
          }
        })
        .width('100%')
        .height('100%')
        // 网页首帧绘制前不露白：底色与平台 --bg-color 一致。
        .backgroundColor($r('app.color.brand_bg'))

      if (!this.loaded) {
        Column({ space: 12 }) {
          LoadingProgress()
            .width(36)
            .height(36)
            .color($r('app.color.ink'))
          Text(this.t('workspace.loading'))
            .fontSize(14)
            .fontColor($r('app.color.text_secondary'))
        }
        .width('100%')
        .height('100%')
        .justifyContent(FlexAlign.Center)
        .backgroundColor($r('app.color.brand_bg'))
      }
      if (this.loadError.length > 0) {
        Column({ space: 16 }) {
          Text(this.t('workspace.load_failed'))
            .fontSize(20)
            .fontWeight(600)
            .fontColor($r('app.color.text_primary'))
          Text(this.loadError)
            .fontSize(13)
            .fontColor($r('app.color.text_secondary'))
            .textAlign(TextAlign.Center)
          Button(this.t('common.retry'))
            .height(44)
            .borderRadius(10)
            .fontColor($r('app.color.on_ink'))
            .backgroundColor($r('app.color.ink'))
            .onClick((): void => {
              this.loadError = '';
              this.loaded = false;
              this.controller.refresh();
            })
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
