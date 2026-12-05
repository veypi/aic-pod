import { common } from '@kit.AbilityKit';
import { AuthManager } from '../shared/AuthManager';
import { L10n } from '../shared/L10n';
import { AuthConfig, emptyAuthConfig, sitePath } from '../shared/Models';
import { openExternal } from '../shared/System';

@Component
export struct ConsentView {
  auth?: AuthManager;
  l10n?: L10n;
  @Prop language: string = 'system';
  server: string = '';
  onAgree: () => void = (): void => {};

  private context: common.UIAbilityContext = getContext(this) as common.UIAbilityContext;
  @State private config: AuthConfig = emptyAuthConfig();
  @State private loading: boolean = true;
  @State private notice: string = '';

  aboutToAppear(): void {
    this.load();
  }

  private t(key: string): string {
    return this.l10n?.t(key, '', this.language) ?? key;
  }

  private async load(): Promise<void> {
    if (this.auth === undefined) {
      this.loading = false;
      return;
    }
    try {
      this.config = await this.auth.fetchAuthConfig();
      if (this.config.termsURL.length === 0 && this.config.privacyURL.length === 0) {
        this.notice = this.t('consent.load_failed');
      }
    } catch (_) {
      this.notice = this.t('consent.load_failed');
    } finally {
      this.loading = false;
    }
  }

  build() {
    Stack({ alignContent: Alignment.Center }) {
      Column()
        .width('100%')
        .height('100%')
        .backgroundColor($r('app.color.scrim'))
        .expandSafeArea([SafeAreaType.SYSTEM], [SafeAreaEdge.TOP, SafeAreaEdge.BOTTOM])
      Column() {
        Column({ space: 10 }) {
          Text(this.t('consent.title').replace(/%@/g, 'ivec.ai'))
            .fontSize(17)
            .fontWeight(600)
            .fontColor($r('app.color.text_primary'))
          Text(this.t('consent.body'))
            .fontSize(13)
            .lineHeight(21)
            .fontColor($r('app.color.text_secondary'))
          Row({ space: 14 }) {
            if (this.config.termsURL.length > 0) {
              Text(this.t('login.terms'))
                .fontSize(13)
                .fontColor($r('app.color.text_primary'))
                .decoration({ type: TextDecorationType.Underline, color: $r('app.color.text_primary') })
                .onClick((): void => {
                  openExternal(this.context, sitePath(this.server, this.config.termsURL))
                    .catch((error: Error): void => {
                      this.notice = error.message;
                    });
                })
            }
            if (this.config.privacyURL.length > 0) {
              Text(this.t('login.privacy'))
                .fontSize(13)
                .fontColor($r('app.color.text_primary'))
                .decoration({ type: TextDecorationType.Underline, color: $r('app.color.text_primary') })
                .onClick((): void => {
                  openExternal(this.context, sitePath(this.server, this.config.privacyURL))
                    .catch((error: Error): void => {
                      this.notice = error.message;
                    });
                })
            }
          }
          .width('100%')

          if (this.notice.length > 0) {
            Text(this.notice)
              .width('100%')
              .fontSize(11)
              .fontColor($r('app.color.text_secondary'))
          }
        }
        .width('100%')
        .padding({ left: 18, right: 18, top: 20, bottom: 16 })

        Button(this.t('consent.agree'))
          .width('100%')
          .height(46)
          .borderRadius(0)
          .fontSize(15)
          .fontWeight(600)
          .fontColor($r('app.color.on_ink'))
          .backgroundColor($r('app.color.ink'))
          .enabled(!this.loading)
          .onClick(this.onAgree)
        Button(this.t('consent.decline'))
          .width('100%')
          .height(40)
          .borderRadius(0)
          .fontSize(14)
          .fontColor($r('app.color.text_secondary'))
          .backgroundColor(Color.Transparent)
          .onClick((): void => {
            this.notice = this.t('consent.decline_notice').replace(/%@/g, 'ivec.ai');
          })
      }
      .width('88%')
      .constraintSize({ maxWidth: 440 })
      .borderRadius(16)
      .clip(true)
      .backgroundColor($r('app.color.surface'))
      .shadow({ radius: 18, color: '#40000000', offsetY: 8 })
    }
    .width('100%')
    .height('100%')
  }
}
