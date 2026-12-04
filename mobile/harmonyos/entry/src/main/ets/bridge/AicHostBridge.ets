import { webview } from '@kit.ArkWeb';
import { AuthManager } from '../shared/AuthManager';
import { AuthError } from '../shared/Errors';
import { AuthState, sameOrigin } from '../shared/Models';

interface BridgeRequest {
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
}

export class AicHostBridge {
  private controller: webview.WebviewController;
  private auth: AuthManager | null = null;
  private server: string = '';
  onOpenSettings: () => void = (): void => {};
  onOpenLogin: () => void = (): void => {};
  onPageError: (message: string) => void = (_message: string): void => {};

  constructor(controller: webview.WebviewController) {
    this.controller = controller;
  }

  configure(auth: AuthManager, server: string): void {
    this.auth = auth;
    this.server = server;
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
    return `(function () {
      if (window.aicHost && window.aicHost.version === 1) return;
      var listeners = {};
      window.__aicHostEmit = function (event, payload) {
        var list = listeners[event] || [];
        list.slice().forEach(function (handler) {
          try { handler(payload); } catch (error) { console.error('aicHost handler failed', error); }
        });
      };
      window.aicHost = {
        version: 1,
        platform: 'harmonyos',
        capabilities: {
          auth: true, accountDelete: true, settings: true,
          share: false, clipboard: false, files: false, notify: false,
          external: false, deeplink: false, theme: false, locale: false
        },
        call: function (method, params) {
          return window.aicHostNative.post(JSON.stringify({method: method, params: params || {}}))
            .then(function (raw) { return JSON.parse(raw); });
        },
        on: function (event, handler) {
          if (typeof handler !== 'function') throw new TypeError('aicHost event handler must be a function');
          var list = listeners[event] || (listeners[event] = []);
          list.push(handler);
          return function () {
            var current = listeners[event] || [];
            var index = current.indexOf(handler);
            if (index >= 0) current.splice(index, 1);
          };
        },
        off: function (event, handler) {
          var current = listeners[event] || [];
          var index = current.indexOf(handler);
          if (index >= 0) current.splice(index, 1);
        }
      };
      function report(message) {
        try { window.aicHost.call('page_error', {message: String(message)}); } catch (_) {}
      }
      window.addEventListener('error', function (event) {
        var where = (event.filename || '') + ':' + (event.lineno || '');
        report((event.message || 'script error') + (where ? ' @ ' + where : ''));
      });
      window.addEventListener('unhandledrejection', function (event) {
        var reason = event.reason;
        report('unhandled rejection: ' + (reason && reason.message ? reason.message : String(reason)));
      });
    })();`;
  }

  emit(event: string, payload: Object): void {
    const eventLiteral = JSON.stringify(event);
    const payloadLiteral = JSON.stringify(payload).replace(/\u2028/g, '\\u2028').replace(/\u2029/g, '\\u2029');
    this.controller.runJavaScript(`window.__aicHostEmit(${eventLiteral}, ${payloadLiteral})`)
      .catch((): void => {});
  }

  async post(raw: string): Promise<string> {
    if (this.auth === null) {
      throw new AuthError('原生认证尚未就绪。');
    }
    const frameURL = this.controller.getLastJavascriptProxyCallingFrameUrl();
    if (!sameOrigin(frameURL, this.server)) {
      throw new AuthError('当前页面无权调用 ivec.ai 原生能力。');
    }
    const request = JSON.parse(raw) as BridgeRequest;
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
        this.onOpenLogin();
        return JSON.stringify({ 'ok': true });
      case 'account_delete':
        await this.auth.deleteAccount(String(params['code_type'] ?? ''), String(params['code'] ?? ''));
        this.onOpenLogin();
        return JSON.stringify({ 'ok': true });
      case 'settings_open':
        this.onOpenSettings();
        return JSON.stringify({ 'ok': true });
      case 'page_error':
        this.onPageError(String(params['message'] ?? ''));
        return JSON.stringify({ 'ok': true });
      default:
        throw new AuthError(`unsupported aicHost method: ${request.method}`);
    }
  }

  emitAuthState(state: AuthState): void {
    this.emit('auth.changed', state);
  }
}
