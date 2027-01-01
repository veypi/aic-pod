//
//  MobileHostRuntime.swift
//  aic-pod · mobile/ios
//
//  托管隐藏 WKWebView 内的 mobile-host.html（共享 JS Host 运行时）：
//  - 独立于工作区 WebView，不加入任何视图树，使用 nonPersistent data store（不共享用户 Cookie）；
//  - 桥消息名 `aicMobileHost`，回包经 `window.__aicMobileHostReceive(<json>)`；
//  - 原生 15s 定时器调用 `window.aicMobileHost.tick()` 防不可见 WebView 定时器节流。
//

import Foundation
import WebKit

@MainActor
final class MobileHostRuntime: NSObject, ObservableObject {
    private final class MessageProxy: NSObject, WKScriptMessageHandler {
        weak var owner: MobileHostRuntime?
        init(_ owner: MobileHostRuntime) { self.owner = owner }
        func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
            owner?.receive(message.body)
        }
    }

    @Published private(set) var isRunning = false
    @Published private(set) var lastStatus: [String: Any] = [:]

    private var webView: WKWebView?
    private let capabilities: MobileHostCapabilityHandler
    private var pageLoaded = false
    private var pageRequested = false
    private var loadError: Error?
    private var timer: Timer?
    private var generation = 0
    private var activeKey: String?
    private var pendingConfigJSON: String?
    private var readyRetryTask: Task<Void, Never>?
    private var pendingInvokes: [UUID: Task<Void, Never>] = [:]
    var onBridgeEvent: (([String: Any]) -> Void)?
    private var pendingBridgeCalls: [String: CheckedContinuation<[String: Any], Error>] = [:]
    private var bridgeCallTimers: [String: Task<Void, Never>] = [:]

    init(capabilities: MobileHostCapabilityHandler? = nil) {
        self.capabilities = capabilities ?? MobileHostCapabilityHandler()
        super.init()
    }

    func setNearbyRelay(_ handler: @escaping ([String: Any]) async throws -> [String: Any]) {
        capabilities.nearbyRelay = handler
    }

    func setNearbyAttached(_ provider: @escaping () -> [[String: Any]]) {
        capabilities.nearbyAttached = provider
    }

    func setUIBridgeHandlers(tabs: @escaping (Int) async throws -> String,
                             script: @escaping (Int, String, [String: String]) async throws -> String) {
        capabilities.uiTabsRunner = tabs
        capabilities.uiScriptRunner = script
    }

    deinit {
        timer?.invalidate()
    }

    // MARK: - 生命周期

    /// 启动（或幂等保持）指定 credential 的运行时。同一 origin + credential 重复调用不重启。
    func start(config: [String: Any]) {
        guard let serverOrigin = config["serverOrigin"] as? String,
              let credential = config["credential"] as? String,
              !serverOrigin.isEmpty, !credential.isEmpty else {
            AicLog.debug("mobile host runtime: invalid start config")
            return
        }
        let key = serverOrigin + "\n" + credential
        if isRunning && activeKey == key { return }
        if isRunning { stop() }

        generation += 1
        isRunning = true
        activeKey = key
        loadError = nil
        capabilities.serverOrigin = serverOrigin

        let webView = ensureWebView()
        do {
            let data = try JSONSerialization.data(withJSONObject: config)
            guard let json = String(data: data, encoding: .utf8) else {
                throw MobileHostFault.internalError("config encoding failed")
            }
            pendingConfigJSON = json
        } catch {
            AicLog.debug("mobile host runtime: failed to encode config")
            stop()
            return
        }
        startTimer()
        if pageLoaded {
            flushPendingStart()
        } else {
            loadPage(webView)
        }
    }

    func stop() {
        failAllBridgeCalls("mobile host stopped")
        generation += 1
        isRunning = false
        activeKey = nil
        pendingConfigJSON = nil
        readyRetryTask?.cancel()
        readyRetryTask = nil
        timer?.invalidate()
        timer = nil
        for (_, task) in pendingInvokes { task.cancel() }
        pendingInvokes.removeAll()
        if let webView, pageLoaded {
            webView.evaluateJavaScript(
                "if (window.aicMobileHost && window.aicMobileHost.stop) { window.aicMobileHost.stop(); }",
                completionHandler: nil
            )
        }
        AicLog.debug("mobile host runtime: stopped")
    }

    // MARK: - 宿主通知桥（工作区 aicHost.call host_sub 等 -> 本隐藏 host WebView 执行）

    func callBridge(method: String, params: [String: Any]) async throws -> [String: Any] {
        guard isRunning, let webView else {
            throw MobileHostFault.unavailable("mobile host runtime is not running")
        }
        let paramsData = try JSONSerialization.data(withJSONObject: params, options: [.fragmentsAllowed])
        let paramsString = String(data: paramsData, encoding: .utf8) ?? "{}"
        let callID = UUID().uuidString
        let timeoutSeconds: Double = method == "host_request"
            ? max(30, Double((params["timeout_ms"] as? NSNumber)?.intValue ?? 0) / 1000.0 + 10)
            : 20

        return try await withCheckedThrowingContinuation { continuation in
            pendingBridgeCalls[callID] = continuation
            bridgeCallTimers[callID] = Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: UInt64(timeoutSeconds * 1_000_000_000))
                guard !Task.isCancelled, let self else { return }
                self.failBridgeCall(callID, message: "host bridge call timed out")
            }
            let script = """
            (function() {
              if (!window.aicMobileHost || typeof window.aicMobileHost.bridgeInvoke !== 'function') return 'missing';
              return window.aicMobileHost.bridgeInvoke(\(AicHostBridge.literal(callID)), \(AicHostBridge.literal(method)), \(AicHostBridge.literal(paramsString)));
            })();
            """
            webView.evaluateJavaScript(script) { [weak self] value, error in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    if let error {
                        self.failBridgeCall(callID, message: error.localizedDescription)
                    } else if (value as? String) != "ok" {
                        self.failBridgeCall(callID, message: "mobile host bridge unavailable")
                    }
                }
            }
        }
    }

    private func handleBridgeChannelMessage(method: String, params: [String: Any]) {
        if method == "host_bridge_result" {
            let callID = params["call_id"] as? String ?? ""
            guard let continuation = pendingBridgeCalls.removeValue(forKey: callID) else { return }
            bridgeCallTimers.removeValue(forKey: callID)?.cancel()
            if params["ok"] as? Bool == true {
                continuation.resume(returning: (params["result"] as? [String: Any]) ?? [:])
            } else {
                continuation.resume(throwing: MobileHostFault.internalError(params["error"] as? String ?? "host bridge call failed"))
            }
            return
        }
        if method == "host_bridge_event" {
            let payload = params["payload"] as? [String: Any] ?? [:]
            onBridgeEvent?(payload)
        }
    }

    private func failBridgeCall(_ callID: String, message: String) {
        guard let continuation = pendingBridgeCalls.removeValue(forKey: callID) else { return }
        bridgeCallTimers.removeValue(forKey: callID)?.cancel()
        continuation.resume(throwing: MobileHostFault.internalError(message))
    }

    private func failAllBridgeCalls(_ message: String) {
        for (_, task) in bridgeCallTimers { task.cancel() }
        bridgeCallTimers.removeAll()
        let all = pendingBridgeCalls
        pendingBridgeCalls.removeAll()
        for (_, continuation) in all {
            continuation.resume(throwing: MobileHostFault.unavailable(message))
        }
    }

    func tickNow() {
        guard isRunning, let webView else { return }
        webView.evaluateJavaScript(
            "if (window.aicMobileHost && window.aicMobileHost.tick) { window.aicMobileHost.tick(); }",
            completionHandler: nil
        )
    }

    // MARK: - WebView

    private func ensureWebView() -> WKWebView {
        if let webView { return webView }
        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .nonPersistent()
        let content = WKUserContentController()
        content.add(MessageProxy(self), name: "aicMobileHost")
        configuration.userContentController = content
        let view = WKWebView(frame: .zero, configuration: configuration)
        view.isOpaque = false
        view.navigationDelegate = self
        self.webView = view
        return view
    }

    private func loadPage(_ webView: WKWebView) {
        guard !pageRequested else { return }
        guard let html = Self.hostHTMLURL() else {
            loadError = MobileHostFault.unavailable("mobile-host.html not bundled")
            AicLog.debug("mobile host runtime: mobile-host.html missing from Bundle")
            return
        }
        pageRequested = true
        webView.loadFileURL(html, allowingReadAccessTo: html.deletingLastPathComponent())
    }

    private static func hostHTMLURL() -> URL? {
        Bundle.main.url(forResource: "mobile-host", withExtension: "html")
            ?? Bundle.main.url(forResource: "mobile-host", withExtension: "html", subdirectory: "Resources")
    }

    private func flushPendingStart() {
        readyRetryTask?.cancel()
        let gen = generation
        readyRetryTask = Task { @MainActor [weak self] in
            for _ in 0..<20 {
                guard !Task.isCancelled, let self, self.isRunning, self.generation == gen else { return }
                if self.pageLoaded, let started = await self.tryStartJS(gen: gen), started {
                    self.pendingConfigJSON = nil
                    return
                }
                try? await Task.sleep(nanoseconds: 300_000_000)
            }
        }
    }

    private func tryStartJS(gen: Int) async -> Bool? {
        guard let json = pendingConfigJSON, let webView else { return false }
        let script = """
        (function() {
          if (!window.aicMobileHost || typeof window.aicMobileHost.start !== 'function') return 'missing-api';
          return window.aicMobileHost.start(\(MobileHostEnvelope.jsStringLiteral(json)));
        })();
        """
        return await withCheckedContinuation { continuation in
            webView.evaluateJavaScript(script) { [weak self] value, error in
                Task { @MainActor [weak self] in
                    guard let self, self.isRunning, self.generation == gen else {
                        continuation.resume(returning: nil)
                        return
                    }
                    if let error {
                        AicLog.debug("mobile host runtime: start js error \(error.localizedDescription)")
                        continuation.resume(returning: false)
                        return
                    }
                    let status = value as? String ?? ""
                    if status == "missing-api" {
                        continuation.resume(returning: false)
                    } else {
                        AicLog.debug("mobile host runtime: start returned \(status)")
                        continuation.resume(returning: true)
                    }
                }
            }
        }
    }

    private func startTimer() {
        timer?.invalidate()
        let timer = Timer(timeInterval: 15, repeats: true) { [weak self] _ in
            Task { @MainActor [weak self] in
                self?.tickNow()
            }
        }
        RunLoop.main.add(timer, forMode: .common)
        self.timer = timer
    }

    // MARK: - JS → 原生消息

    private func receive(_ body: Any) {
        guard let dict = body as? [String: Any], let type = dict["type"] as? String else { return }
        switch type {
        case "invoke":
            guard let id = dict["id"] as? String, let method = dict["method"] as? String else { return }
            let params = dict["params"] as? [String: Any] ?? [:]
            if method == "host_bridge_result" || method == "host_bridge_event" {
                handleBridgeChannelMessage(method: method, params: params)
                sendToJS(MobileHostEnvelope.replyObjectJSON(id: id, ok: true, result: [String: Any]()))
                return
            }
            let gen = generation
            let taskID = UUID()
            let task = Task { @MainActor [weak self] in
                guard let self else { return }
                defer { self.pendingInvokes.removeValue(forKey: taskID) }
                do {
                    let result = try await self.capabilities.handle(method: method, params: params)
                    guard !Task.isCancelled, self.generation == gen, self.isRunning else { return }
                    let json = MobileHostEnvelope.replyObjectJSON(id: id, ok: true, result: result)
                    self.sendToJS(json)
                } catch let fault as MobileHostFault {
                    guard !Task.isCancelled, self.generation == gen, self.isRunning else { return }
                    self.sendToJS(MobileHostEnvelope.replyObjectJSON(
                        id: id, ok: false, errorCode: fault.code, errorMessage: fault.message
                    ))
                } catch {
                    guard !Task.isCancelled, self.generation == gen, self.isRunning else { return }
                    self.sendToJS(MobileHostEnvelope.replyObjectJSON(
                        id: id, ok: false, errorCode: "internal", errorMessage: "native operation failed"
                    ))
                }
            }
            pendingInvokes[taskID] = task

        case "status":
            let status = dict["status"] as? [String: Any] ?? [:]
            lastStatus = status
            let state = status["state"] as? String ?? "unknown"
            let online = status["online"] as? Bool ?? false
            AicLog.debug("mobile host status: state=\(state) online=\(online) host_id=\(status["host_id"] as? String ?? "")")

        case "stop":
            AicLog.debug("mobile host: received stop from JS")
            stop()

        default:
            break
        }
    }

    private func sendToJS(_ jsonObject: String) {
        guard let webView else { return }
        let script = """
        (function() {
          if (typeof window.__aicMobileHostReceive === 'function') {
            window.__aicMobileHostReceive(\(jsonObject));
          }
        })();
        """
        webView.evaluateJavaScript(script) { _, error in
            if let error { AicLog.debug("mobile host reply eval error: \(error.localizedDescription)") }
        }
    }
}

extension MobileHostRuntime: WKNavigationDelegate {
    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        pageLoaded = true
        if isRunning, pendingConfigJSON != nil {
            flushPendingStart()
        }
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        pageLoaded = false
        pageRequested = false
        loadError = error
        AicLog.debug("mobile host html load failed: \(error.localizedDescription)")
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        pageLoaded = false
        pageRequested = false
        loadError = error
        AicLog.debug("mobile host html provisional load failed: \(error.localizedDescription)")
    }
}
