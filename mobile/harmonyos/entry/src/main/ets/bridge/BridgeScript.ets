import { ShellPreferences } from '../shared/Preferences';

export function preferencesLiteral(preferences: ShellPreferences): string {
  const snapshot: ShellPreferences = { theme: preferences.theme, locale: preferences.locale };
  return JSON.stringify(snapshot);
}

// 注入网页的 aicHost 引导脚本。幂等：重复注入只刷新偏好快照，不重复挂错误监听。
// 快照放在脚本里，保证文档开始（root.html 自身脚本之前）就能读到设备偏好。
export function bridgeScript(preferences: ShellPreferences): string {
  const snapshot = preferencesLiteral(preferences);
  return `(function () {
  var prefs = ${snapshot};
  var listeners = window.__aicHostListeners || (window.__aicHostListeners = {});
  // 回调桥：post 不同步返回结果，原生处理完经 __aicHostResolve/__aicHostReject 回电。
  var pending = window.__aicHostPending || (window.__aicHostPending = {});
  var seq = window.__aicHostSeq || 0;
  window.__aicHostResolve = function (id, result) {
    var entry = pending[id];
    if (!entry) return;
    delete pending[id];
    entry.resolve(result);
  };
  window.__aicHostReject = function (id, message) {
    var entry = pending[id];
    if (!entry) return;
    delete pending[id];
    entry.reject(new Error(message || 'aicHost call failed'));
  };
  window.__aicHostEmit = function (event, payload) {
    var list = listeners[event] || [];
    list.slice().forEach(function (handler) {
      try { handler(payload); } catch (error) { console.error('aicHost handler failed', error); }
    });
  };
  window.__aicHostApplyPreferences = function (next) {
    if (window.aicHost && next) {
      window.aicHost.preferences = next;
    }
  };
  if (!window.aicHost || window.aicHost.version !== 1) {
    window.aicHost = {
      version: 1,
      platform: 'harmonyos',
      capabilities: {
        auth: true, accountDelete: true, settings: true, screenshot: true,
        share: false, clipboard: false, files: false, notify: false,
        external: false, deeplink: false, theme: true, locale: true
      },
      preferences: prefs,
      call: function (method, params) {
        return new Promise(function (resolve, reject) {
          var id = String(Date.now()) + '.' + String(++seq);
          window.__aicHostSeq = seq;
          pending[id] = { resolve: resolve, reject: reject };
          try {
            window.aicHostNative.post(JSON.stringify({ id: id, method: method, params: params || {} }));
          } catch (error) {
            delete pending[id];
            reject(error);
          }
        });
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
  } else {
    window.aicHost.preferences = prefs;
  }
  if (!window.__aicHostHooks) {
    window.__aicHostHooks = true;
    function report(message) {
      try {
        var pending = window.aicHost.call('page_error', {message: String(message)});
        if (pending && pending.catch) pending.catch(function () {});
      } catch (_) {}
    }
    window.addEventListener('error', function (event) {
      var message = event.message || 'script error';
      // ResizeObserver 循环告警（loop completed / loop limit exceeded）是良性通知：
      // 一帧内通知未发完，布局下一帧照常结算，功能不受影响，不上错误条。
      if (typeof message === 'string' && message.indexOf('ResizeObserver loop') === 0) return;
      var where = (event.filename || '') + ':' + (event.lineno || '');
      report(message + (where ? ' @ ' + where : ''));
    });
    window.addEventListener('unhandledrejection', function (event) {
      var reason = event.reason;
      report('unhandled rejection: ' + (reason && reason.message ? reason.message : String(reason)));
    });
  }
})();`;
}

// 原生偏好变化后把新快照推给已打开的页面。
export function applyPreferencesScript(preferences: ShellPreferences): string {
  return `window.__aicHostApplyPreferences(${preferencesLiteral(preferences)});`;
}
