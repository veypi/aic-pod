import { common } from '@kit.AbilityKit';
import { webview } from '@kit.ArkWeb';
import { AicHostBridge, HostEventBus } from '../bridge/AicHostBridge';
import { AuthManager } from '../shared/AuthManager';
import { sameOrigin, sitePath, WORKSPACE_PATH } from '../shared/Models';
import { openExternal } from '../shared/System';

@Component
export struct WorkspaceView {
  auth?: AuthManager;
  server: string = '';
  onOpenSettings: () => void = (): void => {};
  onOpenLogin: () => void = (): void => {};
  onPageError: (message: string) => void = (_message: string): void => {};

  private controller: webview.WebviewController = new webview.WebviewController();
  private bridge: AicHostBridge = new AicHostBridge(this.controller);
  private context: common.UIAbilityContext = getContext(this) as common.UIAbilityContext;
  @State private loaded: boolean = false;
  @State private loadError: string = '';

  aboutToAppear(): void {
    if (this.auth !== undefined) {
      this.bridge.configure(this.auth, this.server);
    }
    this.bridge.onOpenSettings = this.onOpenSettings;
    this.bridge.onOpenLogin = this.onOpenLogin;
    this.bridge.onPageError = this.onPageError;
    HostEventBus.emit = (event: string, payload: string): void => {
      this.controller.runJavaScript(`window.__aicHostEmit(${JSON.stringify(event)}, ${payload})`)
        .catch((): void => {});
    };
  }

  aboutToDisappear(): void {
    HostEventBus.emit = (_event: string, _payload: string): void => {};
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
        .javaScriptProxy({
          object: this.bridge,
          name: 'aicHostNative',
          methodList: [],
          asyncMethodList: ['post'],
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

      if (!this.loaded) {
        Column({ space: 12 }) {
          LoadingProgress()
            .width(36)
            .height(36)
          Text('正在加载工作区…')
            .fontSize(14)
            .fontColor('#666664')
        }
        .width('100%')
        .height('100%')
        .justifyContent(FlexAlign.Center)
        .backgroundColor('#F7F7F5')
      }
      if (this.loadError.length > 0) {
        Column({ space: 16 }) {
          Text('工作区加载失败')
            .fontSize(20)
            .fontWeight(FontWeight.Medium)
          Text(this.loadError)
            .fontSize(13)
            .fontColor('#666664')
            .textAlign(TextAlign.Center)
          Button('重试')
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
        .backgroundColor('#F7F7F5')
      }
    }
    .width('100%')
    .height('100%')
  }
}
