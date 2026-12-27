//
//  AuthManager.swift
//  aic-pod · mobile/ios
//
//  原生认证管理器：壳是登录态的唯一所有者。
//  它持有 access / refresh token（Keychain），统一执行登录、刷新、登出与注销；
//  WebView 里的 cookie 只是网页请求需要的镜像，刷新后由这里重新下发。
//  刷新只有一个执行者（singleflight），网页与 Pod 不会并发刷新。
//

import Foundation
import UIKit

/// 壳侧认证错误。
enum AuthError: LocalizedError {
    case notSignedIn
    case missingCredentials
    case insecureCredentials
    case emptyCredentials
    case invalidToken
    case accountMismatch
    case badResponse
    case invalidProvider
    case invalidAuthURL
    case superseded
    case server(code: Int, status: Int, message: String)

    /// 需要重新登录（刷新时收到 401 或身份漂移）。
    var requiresRelogin: Bool {
        switch self {
        case .notSignedIn, .accountMismatch: return true
        case let .server(_, status, _): return status == 401
        default: return false
        }
    }

    /// 平台业务码（vigo 的 code，如 40104 凭据错误），没有则为 nil。
    var businessCode: Int? {
        if case let .server(code, _, _) = self, code > 0 { return code }
        return nil
    }

    var errorDescription: String? {
        switch self {
        case .notSignedIn: return "未登录，无法执行该操作。"
        case .missingCredentials: return "登录响应缺少 HttpOnly 会话凭证。"
        case .insecureCredentials: return "登录响应的会话 Cookie 不是 HttpOnly。"
        case .emptyCredentials: return "登录响应的会话 Cookie 为空。"
        case .invalidToken: return "登录响应不是动态 Web access token。"
        case .accountMismatch: return "登录用户与访问凭证不一致。"
        case .badResponse: return "服务返回了无法识别的响应。"
        case .invalidProvider: return "未指定第三方登录提供商。"
        case .invalidAuthURL: return "服务端未返回可用的授权地址。"
        case .superseded: return "登录流程已因登出或切换服务器而取消。"
        case let .server(_, _, message):
            return message.isEmpty ? "服务返回错误。" : message
        }
    }
}

/// 壳侧 HTTP 传输层：不使用系统 cookie 存储，Set-Cookie 由调用方自己处理。
struct AuthTransport {
    var session: URLSession

    static func live() -> AuthTransport {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.httpCookieStorage = nil
        configuration.httpShouldSetCookies = false
        configuration.requestCachePolicy = .reloadIgnoringLocalCacheData
        // 网络不通时不能无限期挂着：按钮会一直灰着，用户看着像"点了没反应"。
        configuration.timeoutIntervalForRequest = 15
        configuration.timeoutIntervalForResource = 30
        return AuthTransport(session: URLSession(configuration: configuration))
    }

    struct Response {
        var data: Data
        var response: HTTPURLResponse
    }

    func request(server: URL, path: String, method: String,
                body: [String: String]?, headers: [String: String]) async throws -> Response {
        let request = try AuthRequest.make(server: server, path: path, method: method,
                                           body: body, headers: headers)
        let (data, response) = try await session.data(for: request)
        guard let http = response as? HTTPURLResponse else { throw AuthError.badResponse }
        guard (200..<300).contains(http.statusCode) else {
            let payload = try? JSONSerialization.jsonObject(with: data) as? [String: Any]
            let message = (payload?["message"] as? String)
                ?? ((payload?["error"] as? [String: Any])?["message"] as? String)
                ?? ""
            let code = (payload?["code"] as? Int)
                ?? ((payload?["error"] as? [String: Any])?["code"] as? Int)
                ?? 0
            throw AuthError.server(code: code, status: http.statusCode, message: message)
        }
        return Response(data: data, response: http)
    }
}

/// 安装实例身份：登录来源声明（client_id / client_name / client_type / client_os）的取值来源。
///
/// client_id 必须每安装实例唯一：服务端按 (用户, client_id) 复用同一行会话凭据，
/// 写死成常量会让一台设备登录顶掉另一台（旧 access / refresh token 立即失效）。
enum InstallIdentity {
    private static let clientIDKey = "client.install_id"

    /// 稳定来源标识：优先 Keychain 持久化（重装后仍在），退回 vendor 标识。
    static var clientID: String {
        if let stored = try? KeychainStore.get(clientIDKey), !stored.isEmpty {
            return stored
        }
        let fallback = UIDevice.current.identifierForVendor?.uuidString ?? UUID().uuidString
        let value = "ios:" + fallback
        try? KeychainStore.set(value, for: clientIDKey)
        return value
    }

    /// 展示名：系统设备名；取不到时用通用名。
    static var deviceName: String {
        let name = UIDevice.current.name.trimmingCharacters(in: .whitespacesAndNewlines)
        return name.isEmpty ? "iPhone" : name
    }

    /// 客户端类型：服务端只作展示与图标区分（建议取值 cli / web / app）。
    static let clientType = "app"

    /// 客户端系统：自由字符串，服务端不做枚举校验。
    static var clientOS: String {
        let system = UIDevice.current.systemName
        let version = UIDevice.current.systemVersion
        return system.isEmpty ? "iOS" : "\(system) \(version)"
    }

    /// 登录来源声明的四个字段（与登录接口同一套 client_* 规则）。
    /// 注意：三方授权 / exchange 接口的 client_type 用于定位提供商配置，
    /// 登录来源在那两处要加 login_ 前缀（见 oauthParams）。
    static var clientParams: [String: String] {
        return [
            "client_id": clientID,
            "client_name": deviceName,
            "client_type": clientType,
            "client_os": clientOS,
        ]
    }

    /// 三方授权 / exchange 用的登录来源声明：键统一加 login_ 前缀。
    static var oauthParams: [String: String] {
        return clientParams.reduce(into: [String: String]()) { result, item in
            result["login_" + item.key] = item.value
        }
    }

    /// 登录来源声明的查询串（三方授权链接用）：&key=value&...
    static var clientQuery: String {
        return oauthParams
            .map { key, value in
                let encoded = value.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) ?? value
                return "&\(key)=\(encoded)"
            }
            .joined()
    }
}

@MainActor
final class AuthManager: ObservableObject {
    /// 当前登录态（不含 token）。
    @Published private(set) var state: AuthState = .signedOut
    /// 当前会话 cookie（壳 → WebView 的唯一来源）。
    @Published private(set) var sessionCookies: [HTTPCookie] = []
    /// 最近一次错误（视图展示用）。
    @Published var errorMessage: String?
    /// 冷启动 / 切服恢复完成前，工作区不能加载，否则过期 Cookie 会先落到 /about。
    @Published private(set) var isReady = false
    /// 恢复所需的刷新遇到网络错误时保留档案并展示重试，不伪装成已登出。
    @Published private(set) var recoveryError: Error?

    /// cookie 同步出口（工作区注入）。
    var cookieSink: (([HTTPCookie]) -> Void)?
    /// 状态变化回调（桥发 auth.changed）。
    var onStateChange: ((AuthState) -> Void)?

    private(set) var server: URL
    private var credentials: AuthCredentials?
    private var refreshTask: Task<AuthState, Error>?
    private var refreshTaskGeneration: Int?
    /// 每次切服 / 登出递增；旧服务器响应不得写回新一代会话。
    private var generation = 0
    /// 主动刷新定时器：access 快过期时自己刷新并重新下发 cookie，
    /// 不依赖有人调 accessToken()（否则 App 静置 15 分钟后网页会判未登录）。
    private var refreshTimer: Task<Void, Never>?
    private let transport: AuthTransport
    private var opaque: OpaqueAuthenticating?
    /// Apple 首次登录尚未绑定时，由下一次密码/验证码登录或注册消费。
    private var pendingTempToken: String?
    private var appleSignInClient: AppleSignInClient?

    init(server: URL, transport: AuthTransport = .live(), opaque: OpaqueAuthenticating? = nil) {
        self.server = server
        self.transport = transport
        self.opaque = opaque
    }

    var isSignedIn: Bool { state.signedIn }

    /// 当前账户名（登录态里取）。
    var currentUser: AuthUser? { state.user }

    // MARK: - 服务器与恢复

    /// 切换平台地址：档案按服务器隔离，换地址即换档案；旧服务器请求全部作废。
    func switchServer(_ url: URL) {
        guard url != server else { return }
        generation += 1
        refreshTask = nil
        refreshTaskGeneration = nil
        stopRefreshTimer()
        server = url
        credentials = nil
        pendingTempToken = nil
        isReady = false
        recoveryError = nil
        publish(state: .signedOut)
        publishCookies([])
        restore()
    }

    /// 冷启动 / 切服恢复：access 临期时先刷新，成功后才允许工作区加载。
    /// 网络错误保留档案并显示原生重试页，绝不把过期 Cookie 交给网页碰运气。
    func restore() {
        isReady = false
        recoveryError = nil
        stopRefreshTimer()
        guard let archive = AuthStore.load(server: server),
              let account = archive.accounts[archive.currentUID] else {
            AicLog.debug("restore: no stored credentials for \(server.absoluteString)")
            credentials = nil
            publish(state: .signedOut)
            publishCookies([])
            isReady = true
            return
        }
        let current = account.credentials
        credentials = current
        AicLog.debug("restore: signed in as \(current.user.id)")
        publish(state: AuthState(signedIn: true, user: current.user, expiresAt: current.expiresAt))
        guard current.needsRefresh() else {
            publishCookies(cookies(for: current))
            startRefreshTimer()
            isReady = true
            return
        }
        let expectedGeneration = generation
        let expectedServer = server
        Task { @MainActor [weak self] in
            guard let self else { return }
            do {
                _ = try await self.refresh()
                self.finishRestore(generation: expectedGeneration, server: expectedServer)
            } catch {
                self.finishRestore(generation: expectedGeneration, server: expectedServer, error: error)
            }
        }
    }

    /// App 回到前台：定时器在后台可能暂停，先复核 access，再让网页继续使用旧 Cookie。
    func resume() {
        guard isReady, let current = credentials else { return }
        // 重试期间保持 recoveryError 非空，避免冷启动恢复门控在刷新成功前先放行工作区；
        // 刷新成功由 refresh() 清 recoveryError。工作区已打开时外层只叠提示，不拆 WebView。
        guard current.needsRefresh() else {
            recoveryError = nil
            // WebKit 可能自行清理过存储；用原生持有的同一份凭据重新镜像。
            publishCookies(cookies(for: current))
            return
        }
        let expectedGeneration = generation
        let expectedServer = server
        Task { @MainActor [weak self] in
            guard let self else { return }
            do {
                _ = try await self.refresh()
            } catch {
                guard self.isCurrent(generation: expectedGeneration, server: expectedServer),
                      self.state.signedIn else { return }
                self.recoveryError = error
            }
        }
    }

    private func finishRestore(generation expectedGeneration: Int, server expectedServer: URL, error: Error? = nil) {
        guard isCurrent(generation: expectedGeneration, server: expectedServer) else { return }
        recoveryError = state.signedIn ? error : nil
        isReady = true
    }

    private func isCurrent(generation expectedGeneration: Int, server expectedServer: URL) -> Bool {
        generation == expectedGeneration && server == expectedServer
    }

    private func assertCurrent(generation expectedGeneration: Int, server expectedServer: URL) throws {
        guard isCurrent(generation: expectedGeneration, server: expectedServer) else { throw AuthError.superseded }
    }

    // MARK: - 登录

    func login(username: String, password: String) async throws {
        let expectedGeneration = generation
        let expectedServer = server
        let first = try await callOpaque("loginInit", [password])
        var body = ["username": username, "message": first.message]
        if let pendingTempToken { body["temp_token"] = pendingTempToken }
        let begin = try await beginOPAQUE(path: "/vb/api/auth/password/login/begin", body: body)
        let final = try await callOpaque("loginFinish", [first.id, begin.message])
        let response = try await transport.request(
            server: expectedServer,
            path: "/vb/api/auth/password/login/finish",
            method: "POST",
            body: ["ceremony_id": begin.ceremonyID, "message": final.message],
            headers: [:]
        )
        try acceptAuthentication(response, generation: expectedGeneration, server: expectedServer)
    }

    func loginCode(type: String, target: String, code: String) async throws {
        var body = ["type": type, "target": target, "code": code]
        if let pendingTempToken { body["temp_token"] = pendingTempToken }
        try await authenticate(path: "/vb/api/auth/login/code", body: body)
    }

    func register(_ input: [String: String]) async throws {
        let expectedGeneration = generation
        let expectedServer = server
        guard let password = input["password"] else { throw AuthError.badResponse }
        let first = try await callOpaque("registrationInit", [password])
        var body = input
        body.removeValue(forKey: "password")
        body["message"] = first.message
        if let pendingTempToken { body["temp_token"] = pendingTempToken }
        let begin = try await beginOPAQUE(path: "/vb/api/auth/password/register/begin", body: body)
        let final = try await callOpaque("registrationFinalize", [first.id, begin.message])
        let response = try await transport.request(
            server: expectedServer,
            path: "/vb/api/auth/password/register/finish",
            method: "POST",
            body: ["ceremony_id": begin.ceremonyID, "message": final.message],
            headers: [:]
        )
        try acceptAuthentication(response, generation: expectedGeneration, server: expectedServer)
    }

    /// 原生 Sign in with Apple。返回值表示 Apple 身份已验证，但还需要登录或注册来绑定。
    func signInWithApple() async throws -> Bool {
        let expectedGeneration = generation
        let expectedServer = server
        pendingTempToken = nil
        let nonceResponse = try await transport.request(
            server: server,
            path: "/vb/api/auth/thirdparty/nonce",
            method: "POST",
            body: ["provider": "apple", "client_type": "app"],
            headers: [:]
        )
        guard let noncePayload = try? JSONSerialization.jsonObject(with: nonceResponse.data) as? [String: Any],
              let nonce = noncePayload["nonce"] as? String, !nonce.isEmpty else {
            throw AuthError.badResponse
        }

        let client = AppleSignInClient()
        appleSignInClient = client
        defer { appleSignInClient = nil }
        let credential = try await client.signIn(nonce: nonce)
        let response = try await transport.request(
            server: expectedServer,
            path: "/vb/api/auth/thirdparty/exchange",
            method: "POST",
            body: [
                "provider": "apple", "client_type": "app",
                "credential": credential.identityToken, "nonce": nonce,
                "profile": credential.profile, "redirect": AppConfig.workspacePath,
                "login_client_id": InstallIdentity.clientID,
                "login_client_name": InstallIdentity.deviceName,
                "login_client_type": InstallIdentity.clientType,
                "login_client_os": InstallIdentity.clientOS,
            ],
            headers: [:]
        )
        guard let payload = try? JSONSerialization.jsonObject(with: response.data) as? [String: Any] else {
            throw AuthError.badResponse
        }
        if payload["need_bind"] as? Bool == true {
            guard let tempToken = payload["temp_token"] as? String, !tempToken.isEmpty else {
                throw AuthError.badResponse
            }
            pendingTempToken = tempToken
            return true
        }
        try acceptAuthentication(response, generation: expectedGeneration, server: expectedServer)
        return false
    }

    /// 取消首次第三方登录的绑定流程，避免后续普通登录误消费暂存票据。
    func cancelThirdPartyBinding() {
        pendingTempToken = nil
    }

    /// App redirect 授权地址；Exchange 流程必须走对应原生 SDK，不经过这里。
    func authorizeThirdParty(provider: String) async throws -> URL {
        let code = provider.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !code.isEmpty else { throw AuthError.invalidProvider }
        let redirect = server.sitePath(AppConfig.workspacePath).absoluteString
        let escapedRedirect = redirect.addingPercentEncoding(withAllowedCharacters: .alphanumerics) ?? redirect
        let path = "/vb/api/auth/authorize/thirdparty?provider=\(code)&client_type=app&redirect=\(escapedRedirect)"
            + InstallIdentity.clientQuery
        let response = try await transport.request(
            server: server, path: path, method: "GET", body: nil, headers: [:]
        )
        guard let payload = try? JSONSerialization.jsonObject(with: response.data) as? [String: Any],
              let raw = payload["auth_url"] as? String,
              let url = URL(string: raw), url.scheme == "https" || url.scheme == "http" else {
            throw AuthError.invalidAuthURL
        }
        return url
    }

    /// 接管会话：三方授权在应用内 WKWebView 里完成后，用会话 cookie 重建登录态。
    func adopt(cookies: [HTTPCookie], now: Date = Date()) throws {
        let access = cookies.first { $0.name.lowercased().hasSuffix("access") }
            ?? cookies.first { JWT.type($0.value) == "access" }
        let refresh = cookies.first { $0.name.lowercased().hasSuffix("refresh") }
            ?? cookies.first { JWT.type($0.value) == "refresh" }
        guard let access, let refresh, !access.value.isEmpty, !refresh.value.isEmpty else {
            throw AuthError.missingCredentials
        }
        let payload = JWT.payload(access.value)
        guard payload?["type"] as? String == "access",
              let uid = JWT.uid(access.value) else {
            throw AuthError.invalidToken
        }
        guard JWT.type(refresh.value) == "refresh", JWT.uid(refresh.value) == uid else {
            throw AuthError.accountMismatch
        }
        let next = AuthCredentials(
            accessToken: access.value,
            refreshToken: refresh.value,
            accessCookieName: access.name,
            refreshCookieName: refresh.name,
            user: AuthUser(id: uid),
            expiresAt: JWT.expiresAt(access.value, fallback: now.addingTimeInterval(900)),
            sessionExpiryCookie: cookies.first { $0.name == "vb_expires" }.map { cookie in
                ParsedCookie(
                    name: cookie.name,
                    value: cookie.value,
                    path: cookie.path,
                    domain: cookie.domain,
                    secure: cookie.isSecure,
                    httpOnly: cookie.isHTTPOnly,
                    expires: cookie.expiresDate
                )
            }
        )
        let expectedGeneration = generation
        let expectedServer = server
        var archive = AuthStore.load(server: expectedServer) ?? AuthArchive()
        archive.accounts[uid] = AuthArchive.Account(credentials: next)
        archive.currentUID = uid
        try AuthStore.save(archive, server: expectedServer)
        try assertCurrent(generation: expectedGeneration, server: expectedServer)
        credentials = next
        recoveryError = nil
        isReady = true
        publish(state: AuthState(signedIn: true, user: next.user, expiresAt: next.expiresAt))
        publishCookies(self.cookies(for: next))
        startRefreshTimer()
    }

    // MARK: - 刷新

    /// 统一刷新（singleflight）：同一代会话共享请求；切服后绝不等旧服务器的 flight。
    @discardableResult
    func refresh() async throws -> AuthState {
        guard let current = credentials else { throw AuthError.notSignedIn }
        let expectedGeneration = generation
        let expectedServer = server
        if let task = refreshTask, refreshTaskGeneration == expectedGeneration {
            return try await task.value
        }

        let task = Task { @MainActor [weak self] () throws -> AuthState in
            guard let self else { throw AuthError.notSignedIn }
            defer {
                if self.refreshTaskGeneration == expectedGeneration {
                    self.refreshTask = nil
                    self.refreshTaskGeneration = nil
                }
            }
            do {
                let response = try await self.transport.request(
                    server: expectedServer,
                    path: "/vb/api/auth/refresh",
                    method: "POST",
                    body: [:],
                    headers: ["Cookie": "\(current.refreshCookieName)=\(current.refreshToken)"]
                )
                try self.assertCurrent(generation: expectedGeneration, server: expectedServer)
                let next = try AuthManager.credentials(from: response, now: Date())
                guard next.user.id == current.user.id else { throw AuthError.accountMismatch }
                var archive = AuthStore.load(server: expectedServer) ?? AuthArchive()
                archive.accounts[next.user.id] = AuthArchive.Account(credentials: next)
                archive.currentUID = next.user.id
                // 存不进去就直接失败：静默丢掉的话，刷新出来的凭据只活在内存里。
                try AuthStore.save(archive, server: expectedServer)
                try self.assertCurrent(generation: expectedGeneration, server: expectedServer)
                self.credentials = next
                self.recoveryError = nil
                self.publish(state: AuthState(signedIn: true, user: next.user, expiresAt: next.expiresAt))
                self.publishCookies(self.cookies(for: next))
                self.startRefreshTimer()
                return self.state
            } catch {
                if (error as? AuthError)?.requiresRelogin == true,
                   self.isCurrent(generation: expectedGeneration, server: expectedServer) {
                    self.clearLocal()
                }
                throw error
            }
        }
        refreshTask = task
        refreshTaskGeneration = expectedGeneration
        return try await task.value
    }

    /// 供后续 Host 接入使用的最新 access token。
    func accessToken() async throws -> String {
        guard let current = credentials else { throw AuthError.notSignedIn }
        if current.needsRefresh() {
            _ = try await refresh()
        }
        return credentials?.accessToken ?? current.accessToken
    }

    // MARK: - 登出与注销

    /// 登出：先吊销服务端会话，再清本机凭据与 cookie。
    func signOut() async {
        let expectedGeneration = generation
        let expectedServer = server
        if let current = credentials {
            _ = try? await transport.request(
                server: expectedServer,
                path: "/vb/api/auth/logout",
                method: "POST",
                body: [:],
                headers: ["Authorization": "Bearer \(current.accessToken)"]
            )
        }
        guard isCurrent(generation: expectedGeneration, server: expectedServer) else { return }
        clearLocal()
    }

    /// 只清本机登录态（凭据、cookie、状态），不请求服务端：
    /// 服务器不可达时用它，避免登出被断网卡住。
    func signOutLocally() async {
        clearLocal()
    }

    /// 注销账号：服务端删除账号，本机凭据一并清掉。
    /// 邮件或短信服务启用时，调用方必须传入 delete_account 用途的验证码。
    func deleteAccount(codeType: String? = nil, code: String? = nil) async throws {
        guard let current = credentials else { throw AuthError.notSignedIn }
        let expectedGeneration = generation
        let expectedServer = server
        var proof: [String: String] = [:]
        if let codeType, !codeType.isEmpty { proof["code_type"] = codeType }
        if let code, !code.isEmpty { proof["code"] = code }
        let response = try await transport.request(
            server: expectedServer,
            path: AppConfig.accountDeletePath,
            method: "DELETE",
            body: proof.isEmpty ? nil : proof,
            headers: ["Authorization": "Bearer \(current.accessToken)"]
        )
        _ = response
        try assertCurrent(generation: expectedGeneration, server: expectedServer)
        clearLocal()
    }

    // MARK: - 内部

    private struct OpaqueBegin {
        var ceremonyID: String
        var message: String
    }

    private func callOpaque(_ method: String, _ args: [String]) async throws -> OpaqueMessage {
        if opaque == nil { opaque = OpaqueClient() }
        do {
            return try await opaque!.call(method, args: args)
        } catch let error as OpaqueError {
            throw AuthError.server(code: error.code, status: error.status, message: error.message)
        }
    }

    private func beginOPAQUE(path: String, body: [String: String]) async throws -> OpaqueBegin {
        let response = try await transport.request(
            server: server, path: path, method: "POST",
            body: body.merging(InstallIdentity.clientParams) { _, new in new },
            headers: [:]
        )
        guard let payload = try? JSONSerialization.jsonObject(with: response.data) as? [String: Any],
              let ceremonyID = payload["ceremony_id"] as? String,
              let message = payload["message"] as? String,
              !ceremonyID.isEmpty, !message.isEmpty else {
            throw AuthError.badResponse
        }
        return OpaqueBegin(ceremonyID: ceremonyID, message: message)
    }

    private func authenticate(path: String, body: [String: String]) async throws {
        AicLog.debug("login: POST \(path) server=\(server.absoluteString)")
        let expectedGeneration = generation
        let expectedServer = server
        let response = try await transport.request(server: expectedServer, path: path, method: "POST",
                                                  body: body.merging(InstallIdentity.clientParams) { _, new in new },
                                                  headers: [:])
        AicLog.debug("login: response status=\(response.response.statusCode)")
        try acceptAuthentication(response, generation: expectedGeneration, server: expectedServer)
    }

    private func acceptAuthentication(_ response: AuthTransport.Response,
                                      generation expectedGeneration: Int, server expectedServer: URL) throws {
        try assertCurrent(generation: expectedGeneration, server: expectedServer)
        let next = try AuthManager.credentials(from: response, now: Date())
        var archive = AuthStore.load(server: expectedServer) ?? AuthArchive()
        let uid = next.user.id
        if !archive.currentUID.isEmpty, archive.currentUID != uid {
            archive.accounts.removeValue(forKey: archive.currentUID)
        }
        archive.accounts[uid] = AuthArchive.Account(credentials: next)
        archive.currentUID = uid
        // 存不进去就直接失败：静默丢掉的话，界面会停在登录页而没有任何提示。
        try AuthStore.save(archive, server: expectedServer)
        try assertCurrent(generation: expectedGeneration, server: expectedServer)
        AicLog.debug("login: credentials persisted, uid=\(uid)")
        credentials = next
        pendingTempToken = nil
        recoveryError = nil
        isReady = true
        publish(state: AuthState(signedIn: true, user: next.user, expiresAt: next.expiresAt))
        publishCookies(cookies(for: next))
        startRefreshTimer()
    }

    /// 清本机登录态（凭据、cookie、状态）。
    private func clearLocal() {
        generation += 1
        refreshTask = nil
        refreshTaskGeneration = nil
        stopRefreshTimer()
        if var archive = AuthStore.load(server: server), !archive.currentUID.isEmpty {
            archive.accounts.removeValue(forKey: archive.currentUID)
            archive.currentUID = ""
            try? AuthStore.save(archive, server: server)
        }
        credentials = nil
        TabSessionStore().clear(server: server)
        pendingTempToken = nil
        recoveryError = nil
        isReady = true
        publish(state: .signedOut)
        publishCookies([])
    }

    private func publish(state: AuthState) {
        AicLog.debug("auth state -> signedIn=\(state.signedIn)")
        self.state = state
        onStateChange?(state)
    }

    private func publishCookies(_ cookies: [HTTPCookie]) {
        sessionCookies = cookies
        cookieSink?(cookies)
    }

    // MARK: - 主动刷新

    /// 每 5 分钟看一眼：access 剩余不足 2 分钟就刷新（singleflight），刷新后 cookie 一起重发。
    private func startRefreshTimer() {
        refreshTimer?.cancel()
        refreshTimer = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 5 * 60 * 1_000_000_000)
                guard let self, let current = self.credentials else { continue }
                guard current.expiresAt <= Date().addingTimeInterval(120) else { continue }
                _ = try? await self.refresh()
            }
        }
    }

    private func stopRefreshTimer() {
        refreshTimer?.cancel()
        refreshTimer = nil
    }

    /// 凭据对应的 cookie（access + refresh + 会话到期提示）。
    private func cookies(for credentials: AuthCredentials) -> [HTTPCookie] {
        guard let host = server.host else { return [] }
        let secure = server.scheme == "https"
        let access = ParsedCookie(
            name: credentials.accessCookieName, value: credentials.accessToken,
            path: "/", domain: host, secure: secure, httpOnly: true, expires: credentials.expiresAt
        )
        let refresh = ParsedCookie(
            name: credentials.refreshCookieName, value: credentials.refreshToken,
            path: "/", domain: host, secure: secure, httpOnly: true, expires: nil
        )
        // 网页端用非 HttpOnly 的 vb_expires 判断「有没有会话、是否已到期」（零请求短路）：
        // 优先原样转发登录/刷新响应里的那条 cookie；冷启动的旧档案没有它，才按 access exp 构造。
        let sessionExpires = credentials.sessionExpiryCookie ?? ParsedCookie(
            name: "vb_expires", value: String(Int(credentials.expiresAt.timeIntervalSince1970)),
            path: "/", domain: host, secure: secure, httpOnly: false, expires: credentials.expiresAt
        )
        return [access, refresh, sessionExpires].compactMap { $0.httpCookie(host: host) }
    }

    /// 从登录 / 刷新响应里取凭据：只认 HttpOnly 的 access + refresh cookie。
    static func credentials(from response: AuthTransport.Response, now: Date) throws -> AuthCredentials {
        let cookies = SetCookie.cookies(from: response.response)
        AicLog.debug("credentials: cookies = \(cookies.map { "\($0.name)(httpOnly=\($0.httpOnly),path=\($0.path))" }.joined(separator: " | "))")
        let access = cookies.first { $0.name.lowercased().hasSuffix("access") }
            ?? cookies.first { JWT.type($0.value) == "access" }
        let refresh = cookies.first { $0.name.lowercased().hasSuffix("refresh") }
            ?? cookies.first { JWT.type($0.value) == "refresh" }
        guard let access, let refresh else {
            AicLog.debug("credentials: access/refresh cookie missing")
            throw AuthError.missingCredentials
        }
        guard access.httpOnly, refresh.httpOnly else {
            AicLog.debug("credentials: cookie not httpOnly (access=\(access.httpOnly), refresh=\(refresh.httpOnly))")
            throw AuthError.insecureCredentials
        }
        guard !access.value.isEmpty, !refresh.value.isEmpty else {
            AicLog.debug("credentials: empty cookie value")
            throw AuthError.emptyCredentials
        }
        let payload = JWT.payload(access.value)
        AicLog.debug("credentials: access claims type=\(payload?["type"] as? String ?? "nil") uid=\((payload?["uid"] as? String) ?? (payload?["sub"] as? String) ?? "nil")")
        guard payload?["type"] as? String == "access" else {
            AicLog.debug("credentials: access token claim mismatch")
            throw AuthError.invalidToken
        }
        guard let uid = JWT.uid(access.value) else {
            AicLog.debug("credentials: uid missing or not 32-hex")
            throw AuthError.invalidToken
        }
        let refreshPayload = JWT.payload(refresh.value)
        guard refreshPayload?["type"] as? String == "refresh", JWT.uid(refresh.value) == uid else {
            AicLog.debug("credentials: refresh token claim mismatch")
            throw AuthError.accountMismatch
        }
        let body = try? JSONSerialization.jsonObject(with: response.data) as? [String: Any]
        let info = body?["user"] as? [String: Any] ?? [:]
        if let bodyID = info["id"] as? String, bodyID != uid {
            AicLog.debug("credentials: user id mismatch (body=\(bodyID), token=\(uid))")
            throw AuthError.accountMismatch
        }
        let user = AuthUser(
            id: uid,
            username: info["username"] as? String,
            nickname: info["nickname"] as? String
        )
        let expiresIn = Double((body?["expires_in"] as? Int) ?? 900)
        let expiresAt = JWT.expiresAt(access.value, fallback: now.addingTimeInterval(expiresIn))
        return AuthCredentials(
            accessToken: access.value,
            refreshToken: refresh.value,
            accessCookieName: access.name,
            refreshCookieName: refresh.name,
            user: user,
            expiresAt: expiresAt,
            sessionExpiryCookie: cookies.first { $0.name == "vb_expires" }
        )
    }
}
