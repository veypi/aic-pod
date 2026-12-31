//
//  AicHostBridge.swift
//  aic-pod · mobile/ios
//
//  网页与原生壳之间的统一桥：window.aicHost。
//  协议（能力、方法、事件）见 aic-pod/docs/reference/client-bridge.md。
//  旧的 ShellBridge 消息（auth.token / auth.signedOut / page.error）不再保留。
//

import Foundation
import WebKit

final class AicHostBridge: NSObject, WKScriptMessageHandler {
    /// 消息通道名（页面侧 window.webkit.messageHandlers.aicHost）。
    static let messageName = "aicHost"

    /// 当前受信任的平台 origin。服务器切换时由 AppCoordinator 同步更新。
    /// 未配置时 fail closed，不处理任何网页调用。
    var trustedServer: URL?

    /// 页面方法 → 宿主实现；返回字典即成功，抛错即失败（不静默回退 Web）。
    var handler: ((String, [String: Any]) async throws -> [String: Any])?
    /// 宿主 → 页面事件。
    var emitter: ((String, [String: Any]) -> Void)?

    /// 承载页面的 WebView（回执与事件都走它）。
    weak var webView: WKWebView?

    private static weak var activeInstance: AicHostBridge?

    override init() {
        super.init()
        AicHostBridge.activeInstance = self
    }

    /// 本壳常驻 host_id（写入 UserDefaults 供下次 documentStart 同步注入，同时实时写回已加载页面，uiBridge 恒开不另注册 web_ host）。
    static var nativeHostID: String = UserDefaults.standard.string(forKey: "aic.native_host_id") ?? "" {
        didSet {
            UserDefaults.standard.set(nativeHostID, forKey: "aic.native_host_id")
            if !nativeHostID.isEmpty {
                AicHostBridge.activeInstance?.evaluate("if (window.aicHost) window.aicHost.host_id = \(AicHostBridge.literal(nativeHostID));")
            }
        }
    }

    /// 当前设备偏好快照（壳是唯一事实源）。
    /// 注入脚本用它，页面也能直接读 window.aicHost.preferences。
    private(set) var preferences: PreferenceSnapshot = .default

    /// 偏好变化后的回调：重新挂注入脚本（保证下次 documentStart 拿到新快照）。
    var onPreferencesChanged: ((PreferenceSnapshot) -> Void)?

    /// 应用新的偏好快照：刷新注入脚本、同步当前页面、广播变化事件。
    ///
    /// - Parameters:
    ///   - snapshot: 新的完整快照。
    ///   - change: 本次变化的维度与新值；nil 表示只是对齐快照（不广播）。
    func applyPreferences(_ snapshot: PreferenceSnapshot,
                          change: (kind: PreferenceKind, value: String)? = nil) {
        preferences = snapshot
        onPreferencesChanged?(snapshot)
        evaluate("window.__aicHostSetPreferences(\(snapshot.jsonLiteral))")
        if let change {
            emit(change.kind.eventName, ["value": change.value])
        }
    }

    /// 注入页面的桥脚本（documentStart 执行）。
    /// 偏好快照写进脚本：页面启动即拿到当前值，不靠异步补写。
    static func script(preferences: PreferenceSnapshot, tabSession: String = "null") -> String {
        let snapshot = preferences.jsonLiteral
        return """
    (function () {
      if (window.aicHost && window.aicHost.version === 1) return;
      var pending = {};
      var listeners = {};
      var seq = 0;

      function post(method, params) {
        return new Promise(function (resolve, reject) {
          var id = 'c' + (++seq);
          pending[id] = { resolve: resolve, reject: reject };
          try {
            window.webkit.messageHandlers.aicHost.postMessage({ id: id, method: method, params: params || {} });
          } catch (error) {
            delete pending[id];
            reject(new Error(String((error && error.message) || error)));
          }
        });
      }

      // 标签会话恢复必须在 profile.js 读取 sessionStorage 之前同步完成。
      var savedTabSession = \(tabSession);
      if (window.top === window && !window.__aicTabSessionRestored) {
        window.__aicTabSessionRestored = true;
        try {
          if (savedTabSession && savedTabSession.url && savedTabSession.session &&
              location.pathname + location.search + location.hash === savedTabSession.url &&
              !sessionStorage.getItem('aic.profile.session')) {
            sessionStorage.setItem('aic.profile.session', savedTabSession.session);
          }
        } catch (_) {}
      }
      if (window.top === window && !window.__aicTabSessionHooks) {
        window.__aicTabSessionHooks = true;
        var tabTimer = null;
        var reportTab = function () {
          tabTimer = null;
          try {
            post('tab_session_save', {
              url: location.pathname + location.search + location.hash,
              session: sessionStorage.getItem('aic.profile.session') || ''
            }).catch(function (error) { console.warn('tab session save failed', error); });
          } catch (_) {}
        };
        var scheduleTabReport = function () {
          try {
            if (tabTimer !== null) clearTimeout(tabTimer);
            tabTimer = setTimeout(reportTab, 150);
          } catch (_) {}
        };
        try {
          var pushState = history.pushState;
          var replaceState = history.replaceState;
          history.pushState = function () {
            var r = pushState.apply(this, arguments);
            scheduleTabReport();
            return r;
          };
          history.replaceState = function () {
            var r = replaceState.apply(this, arguments);
            scheduleTabReport();
            return r;
          };
          window.addEventListener('popstate', scheduleTabReport);
          window.addEventListener('hashchange', scheduleTabReport);
          window.addEventListener('pagehide', reportTab);
          var setItem = Storage.prototype.setItem;
          var removeItem = Storage.prototype.removeItem;
          Storage.prototype.setItem = function (key, value) {
            var r = setItem.apply(this, arguments);
            if (this === window.sessionStorage && String(key) === 'aic.profile.session') scheduleTabReport();
            return r;
          };
          Storage.prototype.removeItem = function (key) {
            var r = removeItem.apply(this, arguments);
            if (this === window.sessionStorage && String(key) === 'aic.profile.session') scheduleTabReport();
            return r;
          };
          scheduleTabReport();
        } catch (_) {}
      }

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
        var list = listeners[event];
        if (!list) return;
        list.slice().forEach(function (handler) {
          try { handler(payload); } catch (error) { console.error('aicHost handler failed', error); }
        });
      };

      window.__aicHostSetPreferences = function (prefs) {
        if (!window.aicHost || !prefs) return;
        if (typeof prefs.theme === 'string') window.aicHost.preferences.theme = prefs.theme;
        if (typeof prefs.locale === 'string') window.aicHost.preferences.locale = prefs.locale;
      };

      window.aicHost = {
        version: 1,
        platform: 'ios',
        host_id: \(AicHostBridge.literal(nativeHostID)),
        preferences: \(snapshot),
        capabilities: {
          uiBridge: true,
          auth: true,
          accountDelete: true,
          settings: true,
          screenshot: true,
          nearby: true,
          share: false,
          clipboard: false,
          files: false,
          pageStorage: true,
          notify: false,
          external: false,
          deeplink: false,
          theme: true,
          locale: true
        },
        call: function (method, params) { return post(method, params); },
        nearby: {
          scan: function (timeout) { return post('nearby_scan', {timeout: timeout || 5}); },
          configure: function (params) { return post('nearby_configure', params || {}); },
          detach: function (hostID) { return post('nearby_detach', {host_id: hostID}); }
        },
        fs: {
          stat: function (path) { return post('fs_stat', {path: path}); },
          list: function (path) { return post('fs_list', {path: path}); },
          mkdir: function (path) { return post('fs_mkdir', {path: path}); },
          create_file: function (path) { return post('fs_create_file', {path: path}); },
          remove: function (path) { return post('fs_remove', {path: path}); },
          read_chunk: function (path, offset, length) {
            return post('fs_read_chunk', {path: path, offset: offset, length: length});
          },
          begin_write: function (path) { return post('fs_begin_write', {path: path}); },
          write_chunk: function (id, data) { return post('fs_write_chunk', {id: id, data: data}); },
          commit_write: function (id) { return post('fs_commit_write', {id: id}); },
          abort_write: function (id) { return post('fs_abort_write', {id: id}); }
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
    })();
    """
    }

    func userContentController(_ userContentController: WKUserContentController,
                               didReceive message: WKScriptMessage) {
        guard message.name == AicHostBridge.messageName else { return }
        // aicHost 只注入主框架；消息处理再次检查框架和真实调用 origin，
        // 防止 iframe 绕过页面脚本直接调用 WKScriptMessageHandler。
        guard message.frameInfo.isMainFrame,
              let server = trustedServer else { return }
        let origin = message.frameInfo.securityOrigin
        guard ServerOrigin.matches(
            scheme: origin.protocol,
            host: origin.host,
            port: origin.port,
            server: server
        ) else {
            AicLog.debug("aicHost rejected untrusted frame origin")
            return
        }
        guard let body = message.body as? [String: Any],
              let id = body["id"] as? String,
              let method = body["method"] as? String else { return }
        let params = body["params"] as? [String: Any] ?? [:]
        Task { @MainActor [weak self] in
            guard let self else { return }
            do {
                let result = try await self.handler?(method, params) ?? [:]
                self.reply(id: id, result: result)
            } catch {
                self.reply(id: id, error: error.localizedDescription)
            }
        }
    }

    /// 宿主 → 页面事件（如 auth.changed）。
    func emit(_ event: String, _ payload: [String: Any]) {
        emitter?(event, payload)
    }

    private func reply(id: String, result: [String: Any]) {
        evaluate("window.__aicHostResolve(\(AicHostBridge.literal(id)), \(AicHostBridge.literal(result)))")
    }

    private func reply(id: String, error message: String) {
        evaluate("window.__aicHostReject(\(AicHostBridge.literal(id)), \(AicHostBridge.literal(message)))")
    }

    private func evaluate(_ script: String) {
        webView?.evaluateJavaScript(script) { _, error in
            if let error {
                AicLog.debug("aicHost evaluate failed: \(String(describing: error))")
            }
        }
    }

    /// JSON 字面量（JSON 是合法 JS 字面量；U+2028/2029 需转义）。
    static func literal(_ value: Any) -> String {
        guard let data = try? JSONSerialization.data(withJSONObject: value, options: [.fragmentsAllowed]),
              let text = String(data: data, encoding: .utf8) else {
            return "null"
        }
        return text
            .replacingOccurrences(of: "\u{2028}", with: "\\u2028")
            .replacingOccurrences(of: "\u{2029}", with: "\\u2029")
    }
}
