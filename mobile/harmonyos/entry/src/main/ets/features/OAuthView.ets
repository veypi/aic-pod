import { webview } from '@kit.ArkWeb';
import { sameOrigin } from '../shared/Models';
import { L10n } from '../shared/L10n';

@Component
export struct OAuthView {
  url: string = '';
  server: string = '';
  l10n?: L10n;
  @Prop language: string = 'system';
  onCookies: (cookies: string) => void = (_cookies: string): void => {};
  onError: (message: string) => void = (_message: string): void => {};
  onCancel: () => void = (): void => {};

  private controller: webview.WebviewController = new webview.WebviewController();
  private finished: boolean = false;

  private t(key: string): string {
    return this.l10n?.t(key, '', this.language) ?? key;
  }

  build() {
    Column() {
      Row() {
        Button(this.t('settings.cancel'))
          .backgroundColor(Color.Transparent)
          .fontColor($r('app.color.ink'))
          .onClick(this.onCancel)
        Blank()
        Text(this.t('oauth.title'))
          .fontSize(17)
          .fontWeight(600)
          .fontColor($r('app.color.text_primary'))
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
    .backgroundColor($r('app.color.brand_bg'))
  }
}
