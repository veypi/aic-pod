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
        // 新建 WKWebView 等价打开同一浏览器标签：直接以最后地址为首个文档。
        let record = TabSessionStore().load(server: auth.server, uid: auth.state.user?.id)
        let initialURL: URL
        if let record, let saved = URL(string: record.url, relativeTo: auth.server)?.absoluteURL {
            initialURL = saved
        } else {
            initialURL = url
        }
        return Coordinator(
            bridge: bridge,
            platformServer: auth.server,
            tabSessionJSON: TabSession.bootstrapJSON(record),
            initialURL: initialURL,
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
        Coordinator.installScripts(controller, preferences: bridge.preferences,
                                   tabSession: context.coordinator.tabSessionJSON)
        // 偏好变了就重装注入脚本：桥脚本带快照，下次 documentStart 必须是新值。
        bridge.onPreferencesChanged = { [weak controller, weak coordinator = context.coordinator] snapshot in
            guard let controller, let coordinator else { return }
            Coordinator.installScripts(controller, preferences: snapshot,
                                       tabSession: coordinator.tabSessionJSON)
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

        // Cookie 操作进入同一串行队列：切服清理、刷新写回和首次加载不会互相穿插。
        // 普通刷新只覆盖当前会话 Cookie，不先清空，避免在途请求撞上短暂空窗。
        auth.cookieSink = { [weak webView, weak coordinator = context.coordinator] cookies in
            guard let webView else { return }
            coordinator?.replaceCookies(cookies, clear: cookies.isEmpty, in: webView)
        }

        // 先清掉旧服务器 Cookie、写入当前会话，再加载；lastPropURL 记壳层传入值，
        // 首次实际加载允许是恢复出的标签地址而不触发二次跳转。
        context.coordinator.lastPropURL = url
        context.coordinator.lastToken = reloadToken
        context.coordinator.load(context.coordinator.initialURL, cookies: auth.sessionCookies, in: webView)
        return webView
    }

    func updateUIView(_ webView: WKWebView, context: Context) {
        // SwiftUI 复用 Coordinator；切服后必须同步最新 origin。
        context.coordinator.platformServer = auth.server
        // 壳层显式导航改 lastPropURL；普通重试/刷新重载当前页面地址而非固定首页。
        if context.coordinator.lastPropURL != url {
            context.coordinator.lastPropURL = url
            context.coordinator.load(url, cookies: auth.sessionCookies, in: webView)
        } else if context.coordinator.lastToken != reloadToken {
            context.coordinator.lastToken = reloadToken
            let target = context.coordinator.currentURL ?? webView.url ?? url
            context.coordinator.load(target, cookies: auth.sessionCookies, in: webView)
        }
    }

    static func dismantleUIView(_ webView: WKWebView, coordinator: Coordinator) {
        coordinator.cancelLoad()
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
        let tabSessionJSON: String
        let initialURL: URL
        var lastPropURL: URL?
        var currentURL: URL?
        var lastToken = 0
        private var loadRequestURL: URL?
        private var loadVersion = 0
        private var syncingCookies = false
        private var cookieJobs: [CookieJob] = []

        private struct CookieJob {
            var cookies: [HTTPCookie]
            var clear: Bool
            var completion: () -> Void
        }

        init(bridge: AicHostBridge, platformServer: URL, tabSessionJSON: String,
             initialURL: URL, onStart: @escaping () -> Void = {},
             onLoad: @escaping () -> Void = {}, onFail: @escaping (String) -> Void = { _ in }) {
            self.bridge = bridge
            self.platformServer = platformServer
            self.tabSessionJSON = tabSessionJSON
            self.initialURL = initialURL
            self.currentURL = initialURL
            self.onStart = onStart
            self.onLoad = onLoad
            self.onFail = onFail
        }

        /// 地址加载与 Cookie 写入绑定，回调过期（SwiftUI 已要求另一地址）时不再加载。
        func load(_ url: URL, cookies: [HTTPCookie], in webView: WKWebView) {
            currentURL = url
            loadRequestURL = url
            loadVersion += 1
            let expected = loadVersion
            replaceCookies(cookies, clear: true, in: webView) { [weak self, weak webView] in
                guard let self, let webView, self.loadVersion == expected,
                      self.loadRequestURL == url else { return }
                webView.load(URLRequest(url: url))
            }
        }

        func cancelLoad() {
            loadVersion += 1
        }

        /// 所有 WKHTTPCookieStore 操作串行执行；新任务排队，而不是与旧删除 / 写入并发。
        func replaceCookies(_ cookies: [HTTPCookie], clear: Bool = false,
                            in webView: WKWebView, completion: @escaping () -> Void = {}) {
            cookieJobs.append(CookieJob(cookies: cookies, clear: clear, completion: completion))
            runNextCookieJob(in: webView)
        }

        private func runNextCookieJob(in webView: WKWebView) {
            guard !syncingCookies, !cookieJobs.isEmpty else { return }
            syncingCookies = true
            let job = cookieJobs.removeFirst()
            let store = webView.configuration.websiteDataStore.httpCookieStore
            store.getAllCookies { existing in
                let deleted = DispatchGroup()
                if job.clear {
                    for cookie in existing {
                        deleted.enter()
                        store.delete(cookie) { deleted.leave() }
                    }
                }
                deleted.notify(queue: .main) {
                    let written = DispatchGroup()
                    for cookie in job.cookies {
                        written.enter()
                        store.setCookie(cookie) { written.leave() }
                    }
                    written.notify(queue: .main) {
                        self.syncingCookies = false
                        job.completion()
                        self.runNextCookieJob(in: webView)
                    }
                }
            }
        }

        /// 重装注入脚本：桥脚本里带当前偏好快照，
        /// 偏好变了必须重装，否则下一次 documentStart 注入的是旧值。
        static func installScripts(_ controller: WKUserContentController,
                                   preferences: PreferenceSnapshot,
                                   tabSession: String = "null") {
            controller.removeAllUserScripts()
            controller.addUserScript(WKUserScript(
                source: AicHostBridge.script(preferences: preferences, tabSession: tabSession),
                injectionTime: .atDocumentStart,
                forMainFrameOnly: true
            ))
            controller.addUserScript(WebViewContainer.errorProbeScript)
        }

        func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
            onStart()
        }

        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
            if let current = webView.url {
                currentURL = current
            }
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
                    if navigationAction.targetFrame?.isMainFrame == true {
                        currentURL = target
                    }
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
