import { common } from '@kit.AbilityKit';
import { AuthManager } from '../shared/AuthManager';
import { L10n } from '../shared/L10n';
import { AuthConfig, emptyAuthConfig, sitePath } from '../shared/Models';
import { openExternal } from '../shared/System';

@Component
export struct ConsentView {
  auth?: AuthManager;
  l10n?: L10n;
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
    return this.l10n?.t(key) ?? key;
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
        .backgroundColor('#66000000')
      Column({ space: 14 }) {
        Text(this.t('consent.title').replace(/%@/g, 'ivec.ai'))
          .fontSize(20)
          .fontWeight(FontWeight.Medium)
          .fontColor('#242422')
        Text(this.t('consent.body'))
          .fontSize(13)
          .lineHeight(21)
          .fontColor('#666664')
        Row({ space: 16 }) {
          if (this.config.termsURL.length > 0) {
            Button(this.t('login.terms'))
              .backgroundColor(Color.Transparent)
              .fontColor('#176B57')
              .fontSize(13)
              .padding(0)
              .onClick((): void => {
                openExternal(this.context, sitePath(this.server, this.config.termsURL))
                  .catch((error: Error): void => {
                    this.notice = error.message;
                  });
              })
          }
          if (this.config.privacyURL.length > 0) {
            Button(this.t('login.privacy'))
              .backgroundColor(Color.Transparent)
              .fontColor('#176B57')
              .fontSize(13)
              .padding(0)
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
            .fontSize(12)
            .fontColor('#8A5A00')
        }
        Button(this.t('consent.agree'))
          .width('100%')
          .height(46)
          .fontColor('#FFFFFF')
          .backgroundColor('#176B57')
          .enabled(!this.loading)
          .onClick(this.onAgree)
        Button(this.t('consent.decline'))
          .width('100%')
          .height(40)
          .fontColor('#666664')
          .backgroundColor(Color.Transparent)
          .onClick((): void => {
            this.notice = this.t('consent.decline_notice').replace(/%@/g, 'ivec.ai');
          })
      }
      .width('88%')
      .constraintSize({ maxWidth: 440 })
      .padding(22)
      .borderRadius(18)
      .backgroundColor('#FFFFFF')
      .shadow({ radius: 24, color: '#33000000', offsetY: 8 })
    }
    .width('100%')
    .height('100%')
  }
}
