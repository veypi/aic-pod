import { webview } from '@kit.ArkWeb';
import { sameOrigin } from '../shared/Models';

@Component
export struct OAuthView {
  url: string = '';
  server: string = '';
  onCookies: (cookies: string) => void = (_cookies: string): void => {};
  onError: (message: string) => void = (_message: string): void => {};
  onCancel: () => void = (): void => {};

  private controller: webview.WebviewController = new webview.WebviewController();
  private finished: boolean = false;

  build() {
    Column() {
      Row() {
        Button('取消')
          .backgroundColor(Color.Transparent)
          .fontColor('#333331')
          .onClick(this.onCancel)
        Blank()
        Text('第三方授权')
          .fontSize(17)
          .fontWeight(FontWeight.Medium)
        Blank()
        Text('        ')
      }
      .width('100%')
      .height(52)
      .padding({ left: 8, right: 8 })

      Web({ src: this.url, controller: this.controller })
        .javaScriptAccess(true)
        .domStorageAccess(true)
        .fileAccess(false)
        .onPageEnd((event) => {
          if (this.finished || !sameOrigin(event.url, this.server)) {
            return;
          }
          try {
            const cookies = webview.WebCookieManager.fetchCookieSync(this.server);
            if (cookies.toLowerCase().includes('access')) {
              this.finished = true;
              this.onCookies(cookies);
            }
          } catch (_) {
          }
        })
        .onErrorReceive((event) => {
          if (event.request.isMainFrame() && !this.finished) {
            this.finished = true;
            this.onError(`授权页加载失败：${event.error.getErrorInfo()}`);
          }
        })
        .width('100%')
        .layoutWeight(1)
    }
    .width('100%')
    .height('100%')
    .backgroundColor('#F7F7F5')
  }
}
