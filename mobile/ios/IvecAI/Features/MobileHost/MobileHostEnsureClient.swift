//
//  MobileHostEnsureClient.swift
//  aic-pod · mobile/ios
//
//  移动端顶级 Host 接入：POST /api/link/ensure 注册/复用 Host，仅在本地无匹配凭证时
//  调 POST /api/link/issue 获取稳定 Key（默认 ttl_seconds=315360000，10 年，不是派生模式）。
//  - deviceUUID：每安装实例一个 36 位 UUID，持久化于 Keychain；
//  - composite `<36位host_id>.<4段credential>`：按 serverOrigin + uid 存 Keychain；
//  - access token 只在原生请求头使用，绝不出现在 WebView / JS 侧。
//

import Foundation

private let mobileHostDefaultIssueTTLSeconds: Int64 = 315_360_000

@MainActor
final class MobileHostEnsureClient {

    private enum Key {
        static let deviceUUID = "mobile.host.device_uuid"
        static func credential(origin: String, uid: String) -> String {
            "mobile.host.composite.\(origin).\(uid)"
        }
    }

    private let session: URLSession
    private let deviceNameProvider: (() -> String)?
    private let readSecret: (String) -> String?
    private let writeSecret: (String, String) throws -> Void

    init(session: URLSession? = nil,
         deviceName: (() -> String)? = nil,
         readSecret: ((String) -> String?)? = nil,
         writeSecret: ((String, String) throws -> Void)? = nil) {
        if let session {
            self.session = session
        } else {
            let config = URLSessionConfiguration.ephemeral
            config.httpCookieStorage = nil
            config.httpShouldSetCookies = false
            config.timeoutIntervalForRequest = 20
            config.timeoutIntervalForResource = 30
            self.session = URLSession(configuration: config)
        }
        self.deviceNameProvider = deviceName
        self.readSecret = readSecret ?? { try? KeychainStore.get($0) }
        self.writeSecret = writeSecret ?? { try KeychainStore.set($1, for: $0) }
    }

    func deviceUUID() throws -> String {
        if let stored = readSecret(Key.deviceUUID),
           stored.count == 36, UUID(uuidString: stored) != nil {
            return stored
        }
        let fresh = UUID().uuidString
        try writeSecret(Key.deviceUUID, fresh)
        return fresh
    }

    private func localCredential(origin: String, uid: String) -> MobileHostCredentialInfo? {
        let key = Key.credential(origin: origin, uid: uid)
        guard let raw = readSecret(key), let info = MobileHostCredentialInfo.parse(raw) else {
            return nil
        }
        guard info.uid == uid else { return nil }
        return info
    }

    /// ensure 并按需 issue，返回可用 composite 凭证。本地已有同一 Host 凭证时不重复 Issue。
    /// 网络/HTTP 错误直接抛给上层重试，绝不清登录态。
    func ensure(server: URL, uid: String, ttlSeconds: Int64 = mobileHostDefaultIssueTTLSeconds,
                forceIssue: Bool = false,
                accessTokenProvider: () async throws -> String) async throws -> MobileHostCredentialInfo {
        let cleanOrigin = ServerOrigin.canonical(for: server) ?? server.absoluteString
        let origin = cleanOrigin.hasSuffix("/") ? String(cleanOrigin.dropLast()) : cleanOrigin

        let deviceUUID = try deviceUUID()
        let existing = localCredential(origin: origin, uid: uid)
        let accessToken = try await accessTokenProvider()
        guard !accessToken.isEmpty else {
            throw MobileHostFault.permissionDenied("empty access token for ensure")
        }

        let ensureObj = try await post(
            origin: origin, path: "/api/link/ensure", accessToken: accessToken,
            body: [
                "device_uuid": deviceUUID,
                "name": deviceNameProvider?() ?? InstallIdentity.deviceName,
                "type": "app",
                "os": "ios",
                "parent_host_id": "",
            ]
        )
        guard let hostID = ensureObj["host_id"] as? String, !hostID.isEmpty,
              let ensureUID = ensureObj["uid"] as? String, ensureUID == uid else {
            throw MobileHostFault.unavailable("ensure returned an invalid host identity")
        }

        if !forceIssue, let existing, existing.hostID == hostID, existing.uid == uid, existing.isValid() {
            return existing // 日常本地已有未到期 Credential 不重复 Issue
        }

        let issueTTL = ttlSeconds == 0 ? mobileHostDefaultIssueTTLSeconds : ttlSeconds
        let issueObj = try await post(
            origin: origin, path: "/api/link/issue", accessToken: accessToken,
            body: ["host_id": hostID, "ttl_seconds": issueTTL]
        )
        if let issuedHostID = issueObj["host_id"] as? String, !issuedHostID.isEmpty, issuedHostID != hostID {
            throw MobileHostFault.internalError("issue host_id does not match ensure host_id")
        }
        if let issuedUID = issueObj["uid"] as? String, !issuedUID.isEmpty, issuedUID != uid {
            throw MobileHostFault.permissionDenied("issue credential owner does not match current account")
        }
        guard let rawCredential = issueObj["credential"] as? String,
              let info = MobileHostCredentialInfo.parse(rawCredential),
              info.hostID == hostID, info.uid == uid else {
            throw MobileHostFault.unavailable("issue response missing valid composite credential")
        }
        do {
            try writeSecret(Key.credential(origin: origin, uid: uid), info.composite)
        } catch {
            AicLog.debug("mobile host: failed to persist composite credential: \(error.localizedDescription)")
        }
        return info
    }

    private func post(origin: String, path: String, accessToken: String,
                      body: [String: Any]) async throws -> [String: Any] {
        guard let url = URL(string: origin + path) else {
            throw MobileHostFault.invalidArgument("invalid server origin")
        }
        var request = URLRequest(url: url)
        request.httpMethod = "POST"
        request.setValue("Bearer \(accessToken)", forHTTPHeaderField: "Authorization")
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        request.setValue(origin, forHTTPHeaderField: "Origin")
        request.httpBody = try JSONSerialization.data(withJSONObject: body)

        let (data, response): (Data, URLResponse)
        do {
            (data, response) = try await session.data(for: request)
        } catch {
            throw MobileHostFault.unavailable("\(path) network request failed: \(error.localizedDescription)")
        }
        guard let http = response as? HTTPURLResponse else {
            throw MobileHostFault.unavailable("\(path) returned non-HTTP response")
        }
        guard (200..<300).contains(http.statusCode) else {
            // 401/403 也不清用户登录态、不删本地 composite，交给重试与 AuthManager 自身刷新策略。
            AicLog.debug("mobile host \(path) failed: HTTP \(http.statusCode)")
            if http.statusCode == 401 {
                throw MobileHostFault.permissionDenied("\(path) unauthorized (HTTP 401)")
            }
            throw MobileHostFault.unavailable("\(path) failed with HTTP \(http.statusCode)")
        }
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw MobileHostFault.unavailable("\(path) response is not valid JSON")
        }
        return obj
    }
}
