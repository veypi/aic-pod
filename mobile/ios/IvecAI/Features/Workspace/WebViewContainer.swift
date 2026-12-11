//
//  WebViewContainer.swift
//  aic-pod · mobile/ios
//
//  WKWebView 封装：加载平台工作区，注入 window.aicHost 桥，
//  同步原生认证管理器下发的会话 cookie，并把站外链接交给系统。
//

import SwiftUI
import WebKit

struct WebViewContainer: UIViewRepresentable {
    let url: URL
    /// 原生认证管理器：会话 cookie 的唯一来源。
    let auth: AuthManager
    /// 宿主桥（window.aicHost）。
    let bridge: AicHostBridge
    /// 每次自增都强制重新加载当前地址（重试、切服）。
    let reloadToken: Int
    /// 页面开始加载（遮罩与超时计时从这里起算）。
    var onStart: () -> Void = {}
    /// 页面加载完成（遮罩应撤掉）。
    var onLoad: () -> Void = {}
    /// 页面加载失败。
    var onFail: (String) -> Void = { _ in }

    func makeCoordinator() -> Coordinator {
        Coordinator(
            bridge: bridge,
            platformServer: auth.server,
            onStart: onStart,
            onLoad: onLoad,
            onFail: onFail
        )
    }

    func makeUIView(context: Context) -> WKWebView {
        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .default()
        configuration.defaultWebpagePreferences.allowsContentJavaScript = true

        let controller = WKUserContentController()
        controller.add(bridge, name: AicHostBridge.messageName)
        Coordinator.installScripts(controller, preferences: bridge.preferences)
        // 偏好变了就重装注入脚本：桥脚本带快照，下次 documentStart 必须是新值。
        bridge.onPreferencesChanged = { [weak controller] snapshot in
            guard let controller else { return }
            Coordinator.installScripts(controller, preferences: snapshot)
        }
        configuration.userContentController = controller

        let webView = WKWebView(frame: .zero, configuration: configuration)
        webView.navigationDelegate = context.coordinator
        webView.allowsBackForwardNavigationGestures = true
        webView.scrollView.contentInsetAdjustmentBehavior = .automatic
        // 网页首帧前（SPA 拉模块、认证、Profile 期间）WebView 默认不透明白底，
        // 与原生登录页 / 加载遮罩的品牌底色断层。改透明，空窗期透出 WorkspaceView 的品牌底色。
        webView.isOpaque = false
        webView.backgroundColor = .clear
        webView.scrollView.backgroundColor = .clear

        // 桥：回执与事件都走这个 WebView。
        bridge.webView = webView
        bridge.emitter = { [weak webView] event, payload in
            webView?.evaluateJavaScript(
                "window.__aicHostEmit(\(AicHostBridge.literal(event)), \(AicHostBridge.literal(payload)))"
            )
        }

        // cookie 同步：壳是唯一来源；刷新后这里替换，登出后这里清空。
        let store = webView.configuration.websiteDataStore.httpCookieStore
        auth.cookieSink = { [weak webView] cookies in
            guard let webView else { return }
            let store = webView.configuration.websiteDataStore.httpCookieStore
            if cookies.isEmpty {
                store.getAllCookies { existing in
                    for cookie in existing { store.delete(cookie, completionHandler: nil) }
                }
            } else {
                for cookie in cookies { store.setCookie(cookie) }
            }
        }

        // 先写 cookie 再加载：否则网页首屏请求不带会话。
        // makeUIView 的 cookie 写入是异步的，updateUIView 会紧接着执行；
        // 先登记目标 URL，避免它在 cookie 就绪前额外发起一次无会话加载，
        // 否则网页 401 → auth_open_login → 原生壳刚登录又被弹回登录页。
        context.coordinator.lastLoadedURL = url
        context.coordinator.lastToken = reloadToken
        let cookies = auth.sessionCookies
        if cookies.isEmpty {
            webView.load(URLRequest(url: url))
        } else {
            let group = DispatchGroup()
            for cookie in cookies {
                group.enter()
                store.setCookie(cookie) { group.leave() }
            }
            group.notify(queue: .main) {
                webView.load(URLRequest(url: url))
            }
        }
        return webView
    }

    func updateUIView(_ webView: WKWebView, context: Context) {
        // SwiftUI 复用 Coordinator；切服后必须同步最新 origin。
        context.coordinator.platformServer = auth.server
        // 地址或重载信号变了才重新加载，避免每次 SwiftUI 更新都刷新页面。
        if context.coordinator.lastLoadedURL != url || context.coordinator.lastToken != reloadToken {
            context.coordinator.lastLoadedURL = url
            context.coordinator.lastToken = reloadToken
            webView.load(URLRequest(url: url))
        }
    }

    static func dismantleUIView(_ webView: WKWebView, coordinator: Coordinator) {
        webView.configuration.userContentController.removeScriptMessageHandler(forName: AicHostBridge.messageName)
    }

    /// 注入脚本：把页面里的 JS 报错通过宿主桥回传（白屏时能直接看到原因）。
    private static let errorProbeScript = WKUserScript(source: """
    (function () {
      function report(message) {
        try {
          if (window.aicHost && typeof window.aicHost.call === 'function') {
            window.aicHost.call('page_error', { message: String(message) });
          }
        } catch (_) {}
      }
      window.addEventListener('error', function (e) {
        var message = e.message || 'script error';
        // ResizeObserver 循环告警（loop completed / loop limit exceeded）是良性通知：
        // 一帧内通知未发完，布局下一帧照常结算，功能不受影响，不上错误条。
        if (typeof message === 'string' && message.indexOf('ResizeObserver loop') === 0) return;
        var where = (e.filename || '') + ':' + (e.lineno || '');
        report(message + (where ? ' @ ' + where : ''));
      });
      window.addEventListener('unhandledrejection', function (e) {
        var reason = e.reason;
        report('unhandled rejection: ' + (reason && reason.message ? reason.message : String(reason)));
      });
    })();
    """, injectionTime: .atDocumentStart, forMainFrameOnly: false)

    final class Coordinator: NSObject, WKNavigationDelegate {
        let bridge: AicHostBridge
        /// 平台 origin：只有同源页面留在壳内，站外链接交给系统。
        var platformServer: URL
        let onStart: () -> Void
        let onLoad: () -> Void
        let onFail: (String) -> Void
        var lastLoadedURL: URL?
        var lastToken = 0

        init(bridge: AicHostBridge, platformServer: URL,
             onStart: @escaping () -> Void = {}, onLoad: @escaping () -> Void = {},
             onFail: @escaping (String) -> Void = { _ in }) {
            self.bridge = bridge
            self.platformServer = platformServer
            self.onStart = onStart
            self.onLoad = onLoad
            self.onFail = onFail
        }

        /// 重装注入脚本：桥脚本里带当前偏好快照，
        /// 偏好变了必须重装，否则下一次 documentStart 注入的是旧值。
        static func installScripts(_ controller: WKUserContentController,
                                   preferences: PreferenceSnapshot) {
            controller.removeAllUserScripts()
            controller.addUserScript(WKUserScript(
                source: AicHostBridge.script(preferences: preferences),
                injectionTime: .atDocumentStart,
                forMainFrameOnly: true
            ))
            controller.addUserScript(WebViewContainer.errorProbeScript)
        }

        func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
            onStart()
        }

        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
            onLoad()
        }

        func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
            onFail(error.localizedDescription)
        }

        func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
            onFail(error.localizedDescription)
        }

        func webView(_ webView: WKWebView,
                     decidePolicyFor navigationAction: WKNavigationAction,
                     decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
            guard let target = navigationAction.request.url else {
                decisionHandler(.allow)
                return
            }
            if target.scheme == "http" || target.scheme == "https" {
                if ServerOrigin.matches(target, server: platformServer) {
                    decisionHandler(.allow)
                } else {
                    decisionHandler(.cancel)
                    UIApplication.shared.open(target)
                }
            } else {
                decisionHandler(.cancel)
                UIApplication.shared.open(target)
            }
        }
    }
}
