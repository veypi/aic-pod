import { common } from '@kit.AbilityKit';
import { webview } from '@kit.ArkWeb';
import { AuthManager } from '../shared/AuthManager';
import { L10n } from '../shared/L10n';
import { AuthConfig, AuthProvider, emptyAuthConfig, sitePath } from '../shared/Models';
import { isHuaweiSignInCancelled } from '../shared/HuaweiSignIn';
import { openExternal } from '../shared/System';

class EmptyOpaqueProxy {
  complete(_id: string, _payload: string): void {
  }
}

@Component
export struct LoginView {
  auth?: AuthManager;
  l10n?: L10n;
  // 语言变化驱动本页重新求值所有文案（含 @Builder 的按值参数）。
  @Prop language: string = 'system';
  server: string = '';
  consentAt: number = 0;
  onConsent: () => void = (): void => {};
  onOpenSettings: () => void = (): void => {};
  onOAuth: (url: string) => void = (_url: string): void => {};

  private context: common.UIAbilityContext = getContext(this) as common.UIAbilityContext;
  @State private config: AuthConfig = emptyAuthConfig();
  @State private providers: AuthProvider[] = [];
  @State private isRegister: boolean = false;
  @State private useCode: boolean = false;
  @State private username: string = '';
  @State private password: string = '';
  @State private confirmPassword: string = '';
  @State private codeTarget: string = '';
  @State private code: string = '';
  @State private email: string = '';
  @State private emailCode: string = '';
  @State private phone: string = '';
  @State private phoneCode: string = '';
  @State private legalAgreed: boolean = false;
  @State private busy: boolean = false;
  @State private error: string = '';
  // 第三方身份已验证、等待登录/注册绑定：非空时进入绑定态 UI。
  @State private bindingProvider: string = '';
  @State private countdown: number = 0;
  private timer: number = -1;
  private opaqueController: webview.WebviewController = new webview.WebviewController();
  private opaqueProxy: Object = new EmptyOpaqueProxy();

  aboutToAppear(): void {
    this.legalAgreed = this.consentAt > 0;
    if (this.auth !== undefined) {
      this.auth.opaque.attach(this.opaqueController);
      this.opaqueProxy = this.auth.opaque.proxy;
    }
    this.load();
  }

  aboutToDisappear(): void {
    if (this.timer >= 0) {
      clearInterval(this.timer);
      this.timer = -1;
    }
  }

  private t(key: string, argument: string = ''): string {
    // 传入 @Prop language：语言切换时所有文案节点重新求值。
    return this.l10n?.t(key, argument, this.language) ?? key;
  }

  private submitTitle(): string {
    if (this.bindingProvider.length > 0) {
      return this.isRegister ? this.t('login.binding_register_submit') : this.t('login.binding_submit');
    }
    return this.isRegister ? this.t('login.register') : this.t('login.submit');
  }

  private switchTitle(): string {
    if (this.bindingProvider.length > 0) {
      return this.isRegister ? this.t('login.binding_have_account') : this.t('login.binding_no_account');
    }
    return this.isRegister ? this.t('login.have_account') : this.t('login.no_account');
  }

  private cancelBinding(): void {
    this.auth?.cancelThirdPartyBinding();
    this.bindingProvider = '';
    this.error = '';
  }

  private async load(): Promise<void> {
    if (this.auth === undefined) {
      return;
    }
    try {
      this.config = await this.auth.fetchAuthConfig();
    } catch (error) {
      this.error = this.l10n?.error(error as Object) ?? String(error);
      return;
    }
    try {
      this.providers = await this.auth.fetchProviders();
    } catch (_) {
      this.providers = [];
    }
  }

  private hasDocuments(): boolean {
    return this.config.termsURL.length > 0 || this.config.privacyURL.length > 0;
  }

  private canSubmit(): boolean {
    if (this.busy || (this.hasDocuments() && !this.legalAgreed)) {
      return false;
    }
    if (this.isRegister) {
      if (this.username.trim().length === 0 || this.password.length === 0 ||
        this.password !== this.confirmPassword) {
        return false;
      }
      if (this.config.requireEmail && (this.email.trim().length === 0 || this.emailCode.length === 0)) {
        return false;
      }
      if (this.config.requirePhone && (this.phone.trim().length === 0 || this.phoneCode.length === 0)) {
        return false;
      }
      return true;
    }
    if (this.useCode) {
      return this.codeTarget.trim().length > 0 && this.code.length > 0;
    }
    return this.username.trim().length > 0 && this.password.length > 0;
  }

  private async submit(): Promise<void> {
    if (!this.canSubmit() || this.auth === undefined) {
      return;
    }
    this.busy = true;
    this.error = '';
    try {
      if (this.isRegister) {
        const body: Record<string, string> = {
          'username': this.username.trim(),
          'password': this.password
        };
        if (this.config.requireEmail) {
          body['email'] = this.email.trim();
          body['email_code'] = this.emailCode;
        }
        if (this.config.requirePhone) {
          body['phone'] = this.phone.trim();
          body['phone_code'] = this.phoneCode;
        }
        await this.auth.register(body);
      } else if (this.useCode) {
        const type = this.codeTarget.includes('@') ? 'email' : 'sms';
        await this.auth.loginCode(type, this.codeTarget.trim(), this.code);
      } else {
        await this.auth.login(this.username.trim(), this.password);
      }
      this.password = '';
      this.confirmPassword = '';
      this.bindingProvider = '';
    } catch (error) {
      this.error = this.l10n?.error(error as Object) ?? String(error);
    } finally {
      this.busy = false;
    }
  }

  private async sendCode(type: string, target: string, purpose: string): Promise<void> {
    if (this.auth === undefined || this.countdown > 0) {
      return;
    }
    if (target.trim().length === 0) {
      this.error = this.t('login.target_required');
      return;
    }
    try {
      await this.auth.sendVerificationCode(type, target.trim(), purpose);
      this.error = '';
      this.countdown = 60;
      this.timer = setInterval((): void => {
        this.countdown -= 1;
        if (this.countdown <= 0 && this.timer >= 0) {
          clearInterval(this.timer);
          this.timer = -1;
        }
      }, 1000);
    } catch (error) {
      this.error = this.l10n?.error(error as Object) ?? String(error);
    }
  }

  private async startOAuth(provider: AuthProvider): Promise<void> {
    if (this.auth === undefined || this.busy) {
      return;
    }
    this.busy = true;
    this.error = '';
    try {
      if (provider.flow === 'exchange' && provider.code === 'huawei') {
        // 原生 Account Kit 换票；身份未绑定时进入绑定态，由后续登录/注册携带 temp_token。
        if (await this.auth.signInWithHuawei()) {
          this.bindingProvider = provider.name;
          this.isRegister = false;
          this.useCode = false;
        }
        return;
      }
      const url = await this.auth.authorizeThirdParty(provider.code);
      this.onOAuth(url);
    } catch (error) {
      // 用户主动关闭授权页不是错误，静默返回。
      if (isHuaweiSignInCancelled(error as Object)) {
        return;
      }
      this.error = this.l10n?.error(error as Object) ?? String(error);
    } finally {
      this.busy = false;
    }
  }

  private hasProviderIcon(code: string): boolean {
    return ['huawei', 'github', 'google', 'apple', 'wechat', 'dingtalk', 'feishu'].includes(code);
  }

  private providerIcon(code: string): Resource {
    switch (code) {
      case 'huawei':
        return $r('app.media.provider_huawei');
      case 'github':
        return $r('app.media.provider_github');
      case 'google':
        return $r('app.media.provider_google');
      case 'apple':
        return $r('app.media.provider_apple');
      case 'wechat':
        return $r('app.media.provider_wechat');
      case 'dingtalk':
        return $r('app.media.provider_dingtalk');
      default:
        return $r('app.media.provider_feishu');
    }
  }

  // 单色品牌图标跟随前景色（深色下反白）；彩色品牌标识保持原色。
  private monoProviderIcon(code: string): boolean {
    return code === 'github' || code === 'apple' || code === 'google';
  }

  @Builder
  InputField(placeholderKey: string, value: string, password: boolean, onChange: (value: string) => void) {
    TextInput({ placeholder: this.t(placeholderKey), text: value })
      .type(password ? InputType.Password : InputType.Normal)
      .height(46)
      .fontSize(15)
      .fontColor($r('app.color.text_primary'))
      .placeholderColor($r('app.color.text_secondary'))
      .padding({ left: 13, right: 13 })
      .borderRadius(10)
      .backgroundColor($r('app.color.surface'))
      .border({ width: 1, color: $r('app.color.border') })
      .onChange(onChange)
  }

  @Builder
  SendButton(type: string, target: string, purpose: string) {
    Button(this.countdown > 0 ? `${this.countdown}s` : this.t('login.send_code'))
      .width(92)
      .height(46)
      .fontSize(13)
      .fontColor(this.countdown > 0 ? $r('app.color.text_secondary') : $r('app.color.text_primary'))
      .backgroundColor($r('app.color.surface'))
      .borderRadius(10)
      .border({ width: 1, color: $r('app.color.border') })
      .enabled(this.countdown === 0)
      .onClick((): void => {
        this.sendCode(type, target, purpose);
      })
  }

  @Builder
  LegalLinks() {
    Flex({ wrap: FlexWrap.Wrap }) {
      Toggle({ type: ToggleType.Checkbox, isOn: this.legalAgreed })
        .width(20)
        .height(20)
        .selectedColor($r('app.color.ink'))
        .margin({ right: 8 })
        .onChange((value: boolean): void => {
          this.legalAgreed = value;
          if (value) {
            this.onConsent();
          }
        })
      Text(this.t('consent.agree_prefix'))
        .fontSize(12)
        .fontColor($r('app.color.text_secondary'))
      if (this.config.termsURL.length > 0) {
        Text(this.t('login.terms'))
          .fontSize(12)
          .margin({ left: 4, right: 4 })
          .fontColor($r('app.color.ink'))
          .decoration({ type: TextDecorationType.Underline, color: $r('app.color.ink') })
          .onClick((): void => {
            openExternal(this.context, sitePath(this.server, this.config.termsURL))
              .catch((error: Error): void => {
                this.error = error.message;
              });
          })
      }
      if (this.config.termsURL.length > 0 && this.config.privacyURL.length > 0) {
        Text(this.t('consent.and'))
          .fontSize(12)
          .margin({ left: 4, right: 4 })
          .fontColor($r('app.color.text_secondary'))
      }
      if (this.config.privacyURL.length > 0) {
        Text(this.t('login.privacy'))
          .fontSize(12)
          .margin({ left: 4, right: 4 })
          .fontColor($r('app.color.ink'))
          .decoration({ type: TextDecorationType.Underline, color: $r('app.color.ink') })
          .onClick((): void => {
            openExternal(this.context, sitePath(this.server, this.config.privacyURL))
              .catch((error: Error): void => {
                this.error = error.message;
              });
          })
      }
    }
    .width('100%')
  }

  @Builder
  Segment(titleKey: string, active: boolean, onSelect: () => void) {
    Button(this.t(titleKey))
      .layoutWeight(1)
      .height(32)
      .padding(0)
      .borderRadius(7)
      .fontSize(13)
      .fontWeight(active ? 600 : 400)
      .fontColor(active ? $r('app.color.text_primary') : $r('app.color.text_secondary'))
      .backgroundColor(active ? $r('app.color.surface') : Color.Transparent)
      .onClick(onSelect)
  }

  build() {
    Column() {
      Web({ src: $rawfile('opaque/opaque-bridge.html'), controller: this.opaqueController })
        .javaScriptProxy({
          object: this.opaqueProxy,
          name: 'aicOpaque',
          methodList: ['complete'],
          controller: this.opaqueController
        })
        .fileAccess(true)
        .onPageEnd(() => {
          this.auth?.opaque.markLoaded();
        })
        .width(1)
        .height(1)
        .opacity(0)
      Row() {
        Blank()
        Button() {
          SymbolGlyph($r('sys.symbol.gearshape'))
            .fontSize(20)
            .fontColor([$r('app.color.text_secondary')])
        }
        .width(40)
        .height(40)
        .padding(0)
        .backgroundColor(Color.Transparent)
        .accessibilityText(this.t('settings.title'))
        .onClick(this.onOpenSettings)
      }
      .width('100%')
      .padding({ top: 8 })

      Scroll() {
        Column({ space: 22 }) {
          Column({ space: 10 }) {
          Image($r('app.media.brand_logo'))
            .width(64)
            .height(64)
            .borderRadius(16)
          Text('ivec.ai')
            .fontSize(22)
            .fontWeight(600)
            .fontColor($r('app.color.text_primary'))
          Text(this.bindingProvider.length > 0 ? this.t('login.binding_title') : this.t('login.subtitle'))
            .fontSize(13)
            .fontColor($r('app.color.text_secondary'))
          if (this.bindingProvider.length > 0) {
            Text(this.t('login.binding_subtitle', this.bindingProvider))
              .fontSize(13)
              .fontColor($r('app.color.text_secondary'))
              .textAlign(TextAlign.Center)
          }
        }
        .margin({ top: 4 })

        if (this.providers.length > 0 && !this.isRegister && this.bindingProvider.length === 0) {
          Flex({ wrap: FlexWrap.Wrap, justifyContent: FlexAlign.Center }) {
            ForEach(this.providers, (provider: AuthProvider) => {
              Button() {
                if (this.hasProviderIcon(provider.code)) {
                  if (this.monoProviderIcon(provider.code)) {
                    Image(this.providerIcon(provider.code))
                      .width(22)
                      .height(22)
                      .fillColor($r('app.color.text_primary'))
                  } else {
                    Image(this.providerIcon(provider.code))
                      .width(22)
                      .height(22)
                  }
                } else {
                  Text(provider.name.substring(0, 1).toUpperCase())
                    .fontSize(15)
                    .fontWeight(600)
                    .fontColor($r('app.color.text_primary'))
                }
              }
                .width(44)
                .height(44)
                .margin(5)
                .padding(0)
                .borderRadius(22)
                .backgroundColor(Color.Transparent)
                .border({ width: 1, color: $r('app.color.border') })
                .accessibilityText(provider.name)
                .enabled(!this.busy)
                .onClick((): void => {
                  this.startOAuth(provider);
                })
            }, (provider: AuthProvider): string => provider.code)
          }
          .width('100%')
        }

        if ((this.config.emailCodeEnabled || this.config.smsCodeEnabled) && !this.isRegister) {
          Row() {
            this.Segment('login.password', !this.useCode, (): void => {
              this.useCode = false;
            })
            this.Segment('login.code', this.useCode, (): void => {
              this.useCode = true;
            })
          }
          .width('100%')
          .padding(3)
          .borderRadius(9)
          .backgroundColor($r('app.color.segment_bg'))
        }

        if (this.isRegister) {
          this.InputField('login.username_label', this.username, false,
            (value: string): void => {
              this.username = value;
            })
          this.InputField('login.password_value', this.password, true,
            (value: string): void => {
              this.password = value;
            })
          this.InputField('login.confirm_password', this.confirmPassword, true,
            (value: string): void => {
              this.confirmPassword = value;
            })
          if (this.config.requireEmail) {
            Row({ space: 8 }) {
              this.InputField('login.placeholder_email', this.email, false,
                (value: string): void => {
                  this.email = value;
                })
              this.SendButton('email', this.email, 'register')
            }
            this.InputField('login.email_code_label', this.emailCode, false,
              (value: string): void => {
                this.emailCode = value;
              })
          }
          if (this.config.requirePhone) {
            Row({ space: 8 }) {
              this.InputField('login.placeholder_phone', this.phone, false,
                (value: string): void => {
                  this.phone = value;
                })
              this.SendButton('sms', this.phone, 'register')
            }
            this.InputField('login.phone_code_label', this.phoneCode, false,
              (value: string): void => {
                this.phoneCode = value;
              })
          }
        } else if (this.useCode) {
          Row({ space: 8 }) {
            this.InputField('login.target', this.codeTarget, false,
              (value: string): void => {
                this.codeTarget = value;
              })
            this.SendButton(this.codeTarget.includes('@') ? 'email' : 'sms', this.codeTarget, 'login')
          }
          this.InputField('login.code_value', this.code, false,
            (value: string): void => {
              this.code = value;
            })
        } else {
          this.InputField('login.account', this.username, false,
            (value: string): void => {
              this.username = value;
            })
          this.InputField('login.password_value', this.password, true,
            (value: string): void => {
              this.password = value;
            })
        }

        if (!this.isRegister) {
          Row() {
            Blank()
            Button(this.t('login.forgot'))
              .backgroundColor(Color.Transparent)
              .padding(0)
              .fontSize(13)
              .fontColor($r('app.color.text_secondary'))
              .onClick((): void => {
                openExternal(this.context, sitePath(this.server, '/vb/forgot-password'))
                  .catch((error: Error): void => {
                    this.error = error.message;
                  });
              })
          }
          .width('100%')
        }

        if (this.hasDocuments()) {
          this.LegalLinks()
        }

        if (this.error.length > 0) {
          Text(this.error)
            .width('100%')
            .fontSize(13)
            .fontColor($r('app.color.danger'))
        }

        Button() {
          Row({ space: 8 }) {
            if (this.busy) {
              LoadingProgress()
                .width(16)
                .height(16)
                .color($r('app.color.on_ink'))
            }
            Text(this.submitTitle())
              .fontSize(16)
              .fontWeight(600)
              .fontColor(this.canSubmit() ? $r('app.color.on_ink') : $r('app.color.text_secondary'))
          }
        }
        .width('100%')
        .height(48)
        .borderRadius(10)
        .backgroundColor(this.canSubmit() ? $r('app.color.ink') : $r('app.color.disabled_bg'))
        .enabled(this.canSubmit())
        .onClick((): void => {
          this.submit();
        })

        Button(this.switchTitle())
          .backgroundColor(Color.Transparent)
          .fontSize(13)
          .fontColor($r('app.color.text_secondary'))
          .onClick((): void => {
            this.isRegister = !this.isRegister;
            this.useCode = false;
            this.error = '';
          })

        if (this.bindingProvider.length > 0) {
          Button(this.t('login.binding_cancel'))
            .backgroundColor(Color.Transparent)
            .fontSize(13)
            .fontColor($r('app.color.text_secondary'))
            .onClick((): void => {
              this.cancelBinding();
            })
        }
      }
        .constraintSize({ maxWidth: 520 })
        .width('100%')
        .padding({ left: 28, right: 28, bottom: 40 })
      }
      .layoutWeight(1)
      .width('100%')
      .align(Alignment.Center)
    }
    .width('100%')
    .height('100%')
    .backgroundColor($r('app.color.brand_bg'))
  }
}
