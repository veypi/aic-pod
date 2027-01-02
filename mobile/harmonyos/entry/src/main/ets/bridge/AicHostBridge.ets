import { bundleManager, common } from '@kit.AbilityKit';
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
import { buildWorkspaceUIInvokeScript, parseMobileUIResultParams } from './MobileHostProtocol';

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

interface PendingUIReturn {
  resolve: (value: string) => void;
  reject: (err: Error) => void;
  timer: number;
}

/** 原生 host（MobileHostController）→ 工作区 WebView 的统一 UI 桥：经 aicHost.ui.exec / aicHost.ui.tabs 执行并回调结果。 */
export class WorkspaceUI {
  static controller: webview.WebviewController | null = null;
  static hostID: string = '';
  private static pending: Map<string, PendingUIReturn> = new Map<string, PendingUIReturn>();
  private static seq: number = 0;

  static attach(c: webview.WebviewController): void {
    WorkspaceUI.controller = c;
  }

  /** Ensure 拿到 host_id 后同时更新下次注入快照与当前已加载工作区页的 window.aicHost.host_id。 */
  static updateHostID(id: string): void {
    WorkspaceUI.hostID = id;
    const c = WorkspaceUI.controller;
    if (c !== null) {
      c.runJavaScript('if (window.aicHost) window.aicHost.host_id = ' + JSON.stringify(id) + ';')
        .catch((): void => {});
    }
  }

  static detach(c: webview.WebviewController): void {
    if (WorkspaceUI.controller === c) {
      WorkspaceUI.controller = null;
    }
  }

  static completeFromParams(params: Record<string, Object>): void {
    const d = parseMobileUIResultParams(params);
    const callId = typeof params['call_id'] === 'string' ? String(params['call_id']) : '';
    const p = WorkspaceUI.pending.get(callId);
    if (!p) {
      return;
    }
    WorkspaceUI.pending.delete(callId);
    clearTimeout(p.timer);
    if (d.ok) {
      p.resolve(d.valueJSON);
    } else {
      p.reject(new Error(d.message || 'workspace UI command failed'));
    }
  }

  static invoke(tabID: number, script: string | null, ctx: Object = new Object()): Promise<string> {
    const c = WorkspaceUI.controller;
    if (c === null) {
      return Promise.reject(new Error('Workspace WebView is not ready'));
    }
    const callID = 'wu_' + (++WorkspaceUI.seq).toString(36) + '_' + Date.now().toString(36);
    return new Promise<string>((resolve: (v: string) => void, reject: (e: Error) => void) => {
      const timerId: number = setTimeout((): void => {
        WorkspaceUI.pending.delete(callID);
        reject(new Error('workspace UI call timed out'));
      }, 180000);
      const entry: PendingUIReturn = { resolve: resolve, reject: reject, timer: timerId };
      WorkspaceUI.pending.set(callID, entry);
      const js = buildWorkspaceUIInvokeScript(callID, tabID, script, ctx);
      c.runJavaScript(js).catch((err: Object) => {
        const cur = WorkspaceUI.pending.get(callID);
        if (cur !== undefined) {
          WorkspaceUI.pending.delete(callID);
          clearTimeout(cur.timer);
          reject(new Error(err instanceof Error ? err.message : 'workspace eval failed'));
        }
      });
    });
  }
}

interface PendingHostBridgeCall {
  resolve: (value: Record<string, Object>) => void;
  reject: (err: Error) => void;
  timer: number;
}

/** 工作区 WebView（$client aicHost.call）与隐藏移动 host runtime 之间的异步调用桥。
 * host 在自己的 NATS 连接上订阅执行与通知；页面只收 host.notify 事件。 */
export class WorkspaceHostBridge {
  static invokeHost: ((script: string) => void) | null = null;
  private static pending: Map<string, PendingHostBridgeCall> = new Map<string, PendingHostBridgeCall>();
  private static seq: number = 0;

  static call(method: string, params: Record<string, Object>): Promise<Record<string, Object>> {
    const send = WorkspaceHostBridge.invokeHost;
    if (send === null) {
      return Promise.reject(new Error('mobile host bridge is not attached'));
    }
    const callID: string = 'hb_' + (++WorkspaceHostBridge.seq).toString(36) + '_' + Date.now().toString(36);
    const timeoutMs: number = 20000;
    return new Promise<Record<string, Object>>((resolve: (value: Record<string, Object>) => void, reject: (err: Error) => void) => {
      const timerId: number = setTimeout((): void => {
        WorkspaceHostBridge.pending.delete(callID);
        reject(new Error('host bridge call timed out'));
      }, timeoutMs);
      WorkspaceHostBridge.pending.set(callID, { resolve: resolve, reject: reject, timer: timerId });
      const script: string = 'if (window.aicMobileHost && window.aicMobileHost.bridgeInvoke) { window.aicMobileHost.bridgeInvoke(' +
        JSON.stringify(callID) + ',' + JSON.stringify(method) + ',' + JSON.stringify(JSON.stringify(params)) + '); }';
      try {
        send(script);
      } catch (err) {
        clearTimeout(timerId);
        WorkspaceHostBridge.pending.delete(callID);
        reject(err instanceof Error ? err : new Error('host bridge eval failed'));
      }
    });
  }

  static complete(params: Record<string, Object>): void {
    const callID: string = String(params['call_id'] ?? '');
    const p = WorkspaceHostBridge.pending.get(callID);
    if (!p) {
      return;
    }
    WorkspaceHostBridge.pending.delete(callID);
    clearTimeout(p.timer);
    if (params['ok'] === true) {
      const result = (params['result'] ?? {}) as Record<string, Object>;
      p.resolve(result);
    } else {
      p.reject(new Error(String(params['error'] ?? 'host bridge call failed')));
    }
  }

  static pushEvent(params: Record<string, Object>): void {
    const payload: Object = params['payload'] ?? new Object();
    HostEventBus.emit('host.notify', JSON.stringify(payload));
  }

  static failAll(message: string): void {
    for (const p of WorkspaceHostBridge.pending.values()) {
      clearTimeout(p.timer);
      p.reject(new Error(message));
    }
    WorkspaceHostBridge.pending.clear();
  }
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
    return bridgeScript(this.currentPreferences(), this.sessionBootstrap, WorkspaceUI.hostID);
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

  private appVersionName(): string {
    try {
      return bundleManager.getBundleInfoForSelfSync(0).versionName || '0.2.0';
    } catch (_) {
      return '0.2.0';
    }
  }

  private appVersionCode(): string {
    try {
      return String(bundleManager.getBundleInfoForSelfSync(0).versionCode);
    } catch (_) {
      return '1000003';
    }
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
      case 'mobile_ui_result':
        WorkspaceUI.completeFromParams(params);
        return JSON.stringify({ 'ok': true });
      case 'app_info':
        return JSON.stringify({
          'version': this.appVersionName(),
          'platform': 'harmonyos',
          'build': this.appVersionCode()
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
      case 'host_sub':
      case 'host_unsub':
      case 'host_pub':
      case 'host_status':
        return JSON.stringify(await WorkspaceHostBridge.call(request.method, params));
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
