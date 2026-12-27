import { common } from '@kit.AbilityKit';
import { webview } from '@kit.ArkWeb';
import { image } from '@kit.ImageKit';
import { util } from '@kit.ArkTS';
import { AuthManager } from '../shared/AuthManager';
import { AuthError } from '../shared/Errors';
import { AuthState, sameOrigin } from '../shared/Models';
import { buildTabSession } from '../shared/TabSession';
import { TabSessionStore } from '../shared/TabSessionStore';
import {
  PreferencesHost,
  ShellPreferences,
  defaultPreferences,
  requireLocale,
  requireTheme
} from '../shared/Preferences';
import { bridgeScript } from './BridgeScript';

interface BridgeRequest {
  id: string;
  method: string;
  params: Record<string, Object>;
}

interface URLPermission {
  scheme: string;
  host: string;
  port: string;
  path: string;
}

interface ProxyPermission {
  urlPermissionList: URLPermission[];
}

interface JavaScriptProxyPermission {
  javascriptProxyPermission: ProxyPermission;
}

export class HostEventBus {
  static emit: (event: string, payload: string) => void = (_event: string, _payload: string): void => {};
  static applyPreferences: (preferences: string) => void = (_preferences: string): void => {};
}

export class AicHostBridge {
  private controller: webview.WebviewController;
  private auth: AuthManager | null = null;
  private server: string = '';
  private preferences: PreferencesHost | null = null;
  private context: common.UIAbilityContext | null = null;
  private sessionBootstrap: string = 'null';
  onOpenSettings: () => void = (): void => {};
  onOpenLogin: () => void = (): void => {};
  onPageError: (message: string) => void = (_message: string): void => {};

  constructor(controller: webview.WebviewController) {
    this.controller = controller;
  }

  configure(auth: AuthManager | null, server: string, preferences: PreferencesHost,
    context: common.UIAbilityContext, sessionBootstrap: string = 'null'): void {
    this.auth = auth;
    this.server = server;
    this.preferences = preferences;
    this.context = context;
    this.sessionBootstrap = sessionBootstrap;
  }

  // 壳是偏好的唯一事实源：桥永远从原生读取当前值，不自己缓存一份。
  currentPreferences(): ShellPreferences {
    if (this.preferences === null) {
      return defaultPreferences();
    }
    return this.preferences.preferences();
  }

  permission(server: string): string {
    const match = /^(https?):\/\/([^/:]+|\[[0-9a-fA-F:]+\])(?::([0-9]+))?$/.exec(server);
    if (match === null) {
      return '{}';
    }
    const permission: JavaScriptProxyPermission = {
      'javascriptProxyPermission': {
        'urlPermissionList': [
          {
            'scheme': match[1],
            'host': match[2],
            'port': match[3] ?? '',
            'path': '/'
          }
        ]
      }
    };
    return JSON.stringify(permission);
  }

  script(): string {
    return bridgeScript(this.currentPreferences(), this.sessionBootstrap);
  }

  emit(event: string, payload: Object): void {
    const eventLiteral = JSON.stringify(event);
    const payloadLiteral = JSON.stringify(payload).replace(/\u2028/g, '\\u2028').replace(/\u2029/g, '\\u2029');
    this.controller.runJavaScript(`window.__aicHostEmit(${eventLiteral}, ${payloadLiteral})`)
      .catch((): void => {});
  }

  // ArkWeb 的 async 代理方法在 JS 侧并不返回 Promise（实测返回 number 0），
  // 因此与 iOS 一致走回调桥：post 同步受理，结果经 runJavaScript 回调。
  post(raw: string): string {
    const request = JSON.parse(raw) as BridgeRequest;
    // frame origin 只在 JS 调用栈内有效，必须同步读取。
    const frameURL = this.controller.getLastJavascriptProxyCallingFrameUrl();
    this.handle(request, frameURL)
      .then((result: string): void => {
        this.reply(request.id, result, '');
      })
      .catch((error: Error): void => {
        this.reply(request.id, '', error.message);
      });
    return '';
  }

  private reply(id: string, result: string, error: string): void {
    const idLiteral = JSON.stringify(id);
    let script: string;
    if (error.length > 0) {
      script = `window.__aicHostReject(${idLiteral}, ${JSON.stringify(error)})`;
    } else {
      const literal = result.replace(/\u2028/g, '\\u2028').replace(/\u2029/g, '\\u2029');
      script = `window.__aicHostResolve(${idLiteral}, ${literal})`;
    }
    this.controller.runJavaScript(script).catch((): void => {});
  }

  private async handle(request: BridgeRequest, frameURL: string): Promise<string> {
    if (this.auth === null) {
      throw new AuthError('原生认证尚未就绪。');
    }
    if (!sameOrigin(frameURL, this.server)) {
      throw new AuthError('当前页面无权调用 ivec.ai 原生能力。');
    }
    if (!/^[a-z_]+$/.test(request.method)) {
      throw new AuthError('无效的 aicHost 方法名。');
    }
    const params = request.params ?? {};
    switch (request.method) {
      case 'app_info':
        return JSON.stringify({
          'version': '0.1.0',
          'platform': 'harmonyos',
          'build': '1000000'
        });
      case 'auth_state':
        return JSON.stringify(this.auth.state);
      case 'auth_refresh': {
        const state = await this.auth.refresh();
        return JSON.stringify(state);
      }
      case 'auth_sign_out':
        await this.auth.signOut();
        this.onOpenLogin();
        return JSON.stringify({ 'ok': true });
      case 'auth_open_login':
        // 网页发现 Cookie 失效时先用原生 refresh 票据恢复；断网 / 5xx 保持当前账户，
        // 只有服务端明确清掉会话后才回原生登录页。
        if (this.auth.state.signedIn) {
          try {
            await this.auth.refresh();
            return JSON.stringify({ 'ok': true });
          } catch (error) {
            if (this.auth.state.signedIn) {
              if (error instanceof Error) {
                throw error;
              }
              throw new AuthError(String(error));
            }
          }
        }
        this.onOpenLogin();
        return JSON.stringify({ 'ok': true });
      case 'screenshot':
        return await this.captureScreenshot();
      case 'account_delete':
        await this.auth.deleteAccount(String(params['code_type'] ?? ''), String(params['code'] ?? ''));
        this.onOpenLogin();
        return JSON.stringify({ 'ok': true });
      case 'settings_open':
        this.onOpenSettings();
        return JSON.stringify({ 'ok': true });
      case 'theme_get':
        return JSON.stringify({ 'value': this.currentPreferences().theme });
      case 'locale_get':
        return JSON.stringify({ 'value': this.currentPreferences().locale });
      case 'theme_set':
        return JSON.stringify({ 'value': await this.setPreference('theme', requireTheme(String(params['value'] ?? ''))) });
      case 'locale_set':
        return JSON.stringify({ 'value': await this.setPreference('locale', requireLocale(String(params['value'] ?? ''))) });
      case 'page_error':
        this.onPageError(String(params['message'] ?? ''));
        return JSON.stringify({ 'ok': true });
      case 'tab_session_save':
        // 壳内标签会话：归属取原生当前登录 uid，不信任页面自报 uid。
        if (this.context !== null && this.auth.state.signedIn && this.auth.state.user !== null) {
          const record = buildTabSession(
            this.server,
            this.auth.state.user.id,
            String(params['url'] ?? ''),
            String(params['session'] ?? '')
          );
          if (record !== null) {
            await TabSessionStore.save(this.context, this.server, record);
          }
        }
        return JSON.stringify({ 'ok': true });
      default:
        throw new AuthError(`unsupported aicHost method: ${request.method}`);
    }
  }

  /** 当前 ArkWeb surface 的可见位图，不走 getDisplayMedia，也不需要屏幕共享权限。 */
  private async captureScreenshot(): Promise<string> {
    const surfaceId = this.controller.getSurfaceId();
    if (surfaceId.length === 0) {
      throw new AuthError('screenshot: webview is not ready');
    }
    const pixelMap = await image.createPixelMapFromSurface(surfaceId);
    const packer = image.createImagePacker();
    try {
      const info = pixelMap.getImageInfoSync();
      const data = await packer.packToData(pixelMap, { format: 'image/png', quality: 100 });
      const base64 = new util.Base64Helper().encodeToStringSync(new Uint8Array(data));
      if (base64.length === 0) {
        throw new AuthError('screenshot: empty capture');
      }
      return JSON.stringify({
        'data_url': `data:image/png;base64,${base64}`,
        'width': info.size.width,
        'height': info.size.height
      });
    } finally {
      try {
        await packer.release();
      } finally {
        await pixelMap.release();
      }
    }
  }

  emitAuthState(state: AuthState): void {
    this.emit('auth.changed', state);
  }

  private async setPreference(kind: string, value: string): Promise<string> {
    if (this.preferences === null) {
      throw new AuthError('原生偏好设置尚未就绪。');
    }
    return this.preferences.setPreference(kind, value);
  }
}
