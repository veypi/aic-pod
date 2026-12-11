import Foundation
import WebKit

struct OpaqueMessage {
    var id: String
    var message: String
}

struct OpaqueError: LocalizedError {
    var message: String
    var code: Int
    var status: Int
    var errorDescription: String? { message }
}

protocol OpaqueAuthenticating: AnyObject {
    func call(_ method: String, args: [String]) async throws -> OpaqueMessage
}

/// App Bundle 内的 OPAQUE WASM。WKWebView 不访问网络，HTTP 与 Cookie 仍归 AuthManager。
@MainActor
final class OpaqueClient: NSObject, OpaqueAuthenticating {
    private final class MessageProxy: NSObject, WKScriptMessageHandler {
        weak var owner: OpaqueClient?
        init(_ owner: OpaqueClient) { self.owner = owner }
        func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
            owner?.receive(message.body)
        }
    }

    private let webView: WKWebView
    private let wasmBase64: String
    private var loaded = false
    private var loadError: Error?
    private var prepared = false
    private var loadContinuation: CheckedContinuation<Void, Error>?
    private var prepareTask: Task<Void, Error>?
    private var pending: [String: CheckedContinuation<OpaqueMessage, Error>] = [:]

    override init() {
        let configuration = WKWebViewConfiguration()
        let content = WKUserContentController()
        configuration.userContentController = content
        webView = WKWebView(frame: .zero, configuration: configuration)
        guard let wasm = Self.resource("opaque", ext: "wasm"),
              let data = try? Data(contentsOf: wasm) else {
            wasmBase64 = ""
            super.init()
            return
        }
        wasmBase64 = data.base64EncodedString()
        super.init()
        content.add(MessageProxy(self), name: "aicOpaque")
        webView.navigationDelegate = self
        guard let html = Self.resource("opaque-bridge", ext: "html") else {
            loadError = AuthError.badResponse
            return
        }
        webView.loadFileURL(html, allowingReadAccessTo: html.deletingLastPathComponent())
    }

    private static func resource(_ name: String, ext: String) -> URL? {
        Bundle.main.url(forResource: name, withExtension: ext, subdirectory: "Opaque")
            ?? Bundle.main.url(forResource: name, withExtension: ext)
    }

    func call(_ method: String, args: [String]) async throws -> OpaqueMessage {
        try await prepare()
        let id = UUID().uuidString
        let argsData = try JSONSerialization.data(withJSONObject: args)
        let argsJSON = String(decoding: argsData, as: UTF8.self)
        return try await withCheckedThrowingContinuation { continuation in
            pending[id] = continuation
            let script = "globalThis.vbaseOpaqueBridge.invoke(\(Self.js(id)), \(Self.js(method)), \(Self.js(argsJSON)))"
            webView.evaluateJavaScript(script) { [weak self] _, error in
                guard let error else { return }
                self?.fail(id, error: error)
            }
        }
    }

    private func prepare() async throws {
        if prepared { return }
        if let prepareTask {
            return try await prepareTask.value
        }
        let task = Task { @MainActor [weak self] in
            guard let self else { return }
            guard !self.wasmBase64.isEmpty else { throw AuthError.badResponse }
            try await self.waitForLoad()
            _ = try await self.webView.evaluateJavaScript("globalThis.vbaseOpaquePrepare(\(Self.js(self.wasmBase64)))")
            self.prepared = true
        }
        prepareTask = task
        try await task.value
    }

    private func waitForLoad() async throws {
        if let loadError { throw loadError }
        if loaded { return }
        try await withCheckedThrowingContinuation { continuation in
            loadContinuation = continuation
        }
    }

    private func receive(_ body: Any) {
        guard let dictionary = body as? [String: Any],
              let id = dictionary["id"] as? String,
              let payload = dictionary["payload"] as? String,
              let continuation = pending.removeValue(forKey: id) else { return }
        do {
            continuation.resume(returning: try Self.parse(payload))
        } catch {
            continuation.resume(throwing: error)
        }
    }

    private func fail(_ id: String, error: Error) {
        guard let continuation = pending.removeValue(forKey: id) else { return }
        continuation.resume(throwing: error)
    }

    private static func parse(_ payload: String) throws -> OpaqueMessage {
        let data = Data(payload.utf8)
        guard let root = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw AuthError.badResponse
        }
        if root["ok"] as? Bool == true,
           let result = root["result"] as? [String: Any] {
            return OpaqueMessage(id: result["id"] as? String ?? "", message: result["message"] as? String ?? "")
        }
        throw OpaqueError(
            message: root["error"] as? String ?? "OPAQUE authentication failed",
            code: root["code"] as? Int ?? 0,
            status: root["status"] as? Int ?? 0
        )
    }

    private static func js(_ value: String) -> String {
        let data = try? JSONSerialization.data(withJSONObject: [value])
        guard let data else { return "\"\"" }
        let array = String(decoding: data, as: UTF8.self)
        return String(array.dropFirst().dropLast())
    }
}

extension OpaqueClient: WKNavigationDelegate {
    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        loaded = true
        loadContinuation?.resume()
        loadContinuation = nil
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        loadContinuation?.resume(throwing: error)
        loadContinuation = nil
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        loadContinuation?.resume(throwing: error)
        loadContinuation = nil
    }
}
