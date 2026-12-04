import { common } from '@kit.AbilityKit';
import { AuthManager } from '../shared/AuthManager';
import { L10n } from '../shared/L10n';
import { AuthConfig, AuthProvider, emptyAuthConfig, sitePath } from '../shared/Models';
import { openExternal } from '../shared/System';

@Component
export struct LoginView {
  auth?: AuthManager;
  l10n?: L10n;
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
  @State private countdown: number = 0;
  private timer: number = -1;

  aboutToAppear(): void {
    this.legalAgreed = this.consentAt > 0;
    this.load();
  }

  aboutToDisappear(): void {
    if (this.timer >= 0) {
      clearInterval(this.timer);
      this.timer = -1;
    }
  }

  private t(key: string): string {
    return this.l10n?.t(key) ?? key;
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
      const url = await this.auth.authorizeThirdParty(provider.code);
      this.onOAuth(url);
    } catch (error) {
      this.error = this.l10n?.error(error as Object) ?? String(error);
    } finally {
      this.busy = false;
    }
  }

  @Builder
  InputField(placeholder: string, value: string, password: boolean, onChange: (value: string) => void) {
    TextInput({ placeholder: placeholder, text: value })
      .type(password ? InputType.Password : InputType.Normal)
      .height(46)
      .padding({ left: 13, right: 13 })
      .borderRadius(10)
      .backgroundColor('#FFFFFF')
      .border({ width: 1, color: '#DEDEDA' })
      .onChange(onChange)
  }

  @Builder
  SendButton(type: string, target: string, purpose: string) {
    Button(this.countdown > 0 ? `${this.countdown}s` : this.t('login.send_code'))
      .width(104)
      .height(46)
      .fontSize(13)
      .fontColor('#242422')
      .backgroundColor('#FFFFFF')
      .border({ width: 1, color: '#DEDEDA' })
      .enabled(this.countdown === 0)
      .onClick((): void => {
        this.sendCode(type, target, purpose);
      })
  }

  @Builder
  LegalLinks() {
    Row({ space: 8 }) {
      Toggle({ type: ToggleType.Checkbox, isOn: this.legalAgreed })
        .width(20)
        .height(20)
        .onChange((value: boolean): void => {
          this.legalAgreed = value;
          if (value) {
            this.onConsent();
          }
        })
      Text(this.t('consent.agree_prefix'))
        .fontSize(12)
        .fontColor('#666664')
      if (this.config.termsURL.length > 0) {
        Text(this.t('login.terms'))
          .fontSize(12)
          .fontColor('#176B57')
          .decoration({ type: TextDecorationType.Underline })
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
          .fontColor('#666664')
      }
      if (this.config.privacyURL.length > 0) {
        Text(this.t('login.privacy'))
          .fontSize(12)
          .fontColor('#176B57')
          .decoration({ type: TextDecorationType.Underline })
          .onClick((): void => {
            openExternal(this.context, sitePath(this.server, this.config.privacyURL))
              .catch((error: Error): void => {
                this.error = error.message;
              });
          })
      }
    }
    .width('100%')
    .alignItems(VerticalAlign.Center)
  }

  build() {
    Scroll() {
      Column({ space: 18 }) {
        Row() {
          Blank()
          Button(this.t('settings.title'))
            .height(40)
            .fontSize(14)
            .backgroundColor(Color.Transparent)
            .fontColor('#666664')
            .accessibilityText(this.t('settings.title'))
            .onClick(this.onOpenSettings)
        }
        .width('100%')

        Column({ space: 10 }) {
          Image($r('app.media.brand_logo'))
            .width(64)
            .height(64)
            .borderRadius(16)
          Text('ivec.ai')
            .fontSize(24)
            .fontWeight(FontWeight.Medium)
            .fontColor('#242422')
          Text(this.t('login.subtitle'))
            .fontSize(13)
            .fontColor('#666664')
        }
        .margin({ top: 8, bottom: 4 })

        if (this.providers.length > 0 && !this.isRegister) {
          Flex({ wrap: FlexWrap.Wrap, justifyContent: FlexAlign.Center }) {
            ForEach(this.providers, (provider: AuthProvider) => {
              Button(provider.name)
                .height(40)
                .margin(5)
                .fontSize(13)
                .fontColor('#242422')
                .backgroundColor('#FFFFFF')
                .border({ width: 1, color: '#DEDEDA' })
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
            Button(this.t('login.password'))
              .layoutWeight(1)
              .fontSize(13)
              .fontColor(!this.useCode ? '#FFFFFF' : '#666664')
              .backgroundColor(!this.useCode ? '#176B57' : '#E9E9E6')
              .onClick((): void => {
                this.useCode = false;
              })
            Button(this.t('login.code'))
              .layoutWeight(1)
              .fontSize(13)
              .fontColor(this.useCode ? '#FFFFFF' : '#666664')
              .backgroundColor(this.useCode ? '#176B57' : '#E9E9E6')
              .onClick((): void => {
                this.useCode = true;
              })
          }
          .width('100%')
        }

        if (this.isRegister) {
          this.InputField(this.t('login.username_label'), this.username, false,
            (value: string): void => {
              this.username = value;
            })
          this.InputField(this.t('login.password_value'), this.password, true,
            (value: string): void => {
              this.password = value;
            })
          this.InputField(this.t('login.confirm_password'), this.confirmPassword, true,
            (value: string): void => {
              this.confirmPassword = value;
            })
          if (this.config.requireEmail) {
            Row({ space: 8 }) {
              this.InputField(this.t('login.placeholder_email'), this.email, false,
                (value: string): void => {
                  this.email = value;
                })
              this.SendButton('email', this.email, 'register')
            }
            this.InputField(this.t('login.email_code_label'), this.emailCode, false,
              (value: string): void => {
                this.emailCode = value;
              })
          }
          if (this.config.requirePhone) {
            Row({ space: 8 }) {
              this.InputField(this.t('login.placeholder_phone'), this.phone, false,
                (value: string): void => {
                  this.phone = value;
                })
              this.SendButton('sms', this.phone, 'register')
            }
            this.InputField(this.t('login.phone_code_label'), this.phoneCode, false,
              (value: string): void => {
                this.phoneCode = value;
              })
          }
        } else if (this.useCode) {
          Row({ space: 8 }) {
            this.InputField(this.t('login.target'), this.codeTarget, false,
              (value: string): void => {
                this.codeTarget = value;
              })
            this.SendButton(this.codeTarget.includes('@') ? 'email' : 'sms', this.codeTarget, 'login')
          }
          this.InputField(this.t('login.code_value'), this.code, false,
            (value: string): void => {
              this.code = value;
            })
        } else {
          this.InputField(this.t('login.account'), this.username, false,
            (value: string): void => {
              this.username = value;
            })
          this.InputField(this.t('login.password_value'), this.password, true,
            (value: string): void => {
              this.password = value;
            })
        }

        if (!this.isRegister) {
          Row() {
            Blank()
            Button(this.t('login.forgot'))
              .backgroundColor(Color.Transparent)
              .fontSize(13)
              .fontColor('#666664')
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
            .fontColor('#B42318')
        }

        Button(this.isRegister ? this.t('login.register') : this.t('login.submit'))
          .width('100%')
          .height(48)
          .fontSize(16)
          .fontWeight(FontWeight.Medium)
          .fontColor(this.canSubmit() ? '#FFFFFF' : '#888885')
          .backgroundColor(this.canSubmit() ? '#176B57' : '#DDDDD8')
          .enabled(this.canSubmit())
          .onClick((): void => {
            this.submit();
          })

        Button(this.isRegister ? this.t('login.have_account') : this.t('login.no_account'))
          .backgroundColor(Color.Transparent)
          .fontSize(13)
          .fontColor('#666664')
          .onClick((): void => {
            this.isRegister = !this.isRegister;
            this.useCode = false;
            this.error = '';
          })
      }
      .constraintSize({ maxWidth: 520 })
      .width('100%')
      .padding({ left: 28, right: 28, top: 8, bottom: 40 })
    }
    .align(Alignment.Top)
    .width('100%')
    .height('100%')
    .backgroundColor('#F7F7F5')
  }
}
