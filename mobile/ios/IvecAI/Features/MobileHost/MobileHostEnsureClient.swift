//
//  MobileHostEnsureClient.swift
//  aic-pod · mobile/ios
//
//  派生移动端 Host 设备凭证（POST <serverOrigin>/api/nc/ensure）。
//  - deviceUUID：每安装实例一个 36 位 UUID，持久化于 Keychain；
//  - composite `<36位host_id>.<4段credential>`：按 serverOrigin + uid 存 Keychain；
//  - access token 只在原生请求头使用，绝不出现在 WebView / JS 侧。
//

import Foundation

@MainActor
final class MobileHostEnsureClient {
    private enum Key {
        static let deviceUUID = "mobile.host.device_uuid"
        static func credential(origin: String, uid: String) -> String {
            "mobile.host.composite.\(origin).\(uid)"
        }
    }

    private let session: URLSession

    init(session: URLSession? = nil) {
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
    }

    func deviceUUID() throws -> String {
        if let stored = try? KeychainStore.get(Key.deviceUUID),
           stored.count == 36, UUID(uuidString: stored) != nil {
            return stored
        }
        let fresh = UUID().uuidString
        try KeychainStore.set(fresh, for: Key.deviceUUID)
        return fresh
    }

    private func localCredential(origin: String, uid: String) -> MobileHostCredentialInfo? {
        let key = Key.credential(origin: origin, uid: uid)
        guard let raw = try? KeychainStore.get(key), let info = MobileHostCredentialInfo.parse(raw) else {
            return nil
        }
        guard info.uid == uid else { return nil }
        return info
    }

    /// ensure 并返回可用 composite 凭证。网络/HTTP 错误直接抛给上层重试，绝不清登录态。
    func ensure(server: URL, uid: String,
                accessTokenProvider: () async throws -> String) async throws -> MobileHostCredentialInfo {
        let cleanOrigin = ServerOrigin.canonical(for: server) ?? server.absoluteString
        let normalizedOrigin = cleanOrigin.hasSuffix("/") ? String(cleanOrigin.dropLast()) : cleanOrigin

        let deviceUUID = try deviceUUID()
        var existing = localCredential(origin: normalizedOrigin, uid: uid)
        let accessToken = try await accessTokenProvider()
        guard !accessToken.isEmpty else {
            throw MobileHostFault.permissionDenied("empty access token for ensure")
        }

        for attempt in 0..<2 {
            let presentedCredential = attempt == 0 ? (existing?.authToken ?? "") : ""
            let payload = try await postEnsure(
                origin: normalizedOrigin,
                accessToken: accessToken,
                body: [
                    "device_uuid": deviceUUID,
                    "client_id": deviceUUID,
                    "client_name": InstallIdentity.deviceName,
                    "client_type": "app",
                    "client_os": "ios",
                    "credential": presentedCredential,
                ]
            )

            if payload.reused {
                if let local = existing,
                   payload.hostID.isEmpty || payload.hostID == local.hostID,
                   payload.uid.isEmpty || payload.uid == local.uid {
                    return local
                }
                // reused 但本地无匹配凭证：去掉出示的旧凭证重试一次强制签发新凭证。
                existing = nil
                continue
            }

            guard let issued = payload.credential, let info = MobileHostCredentialInfo.parse(issued) else {
                throw MobileHostFault.unavailable("ensure response missing valid credential")
            }
            if !payload.hostID.isEmpty, info.hostID != payload.hostID {
                throw MobileHostFault.internalError("ensure host_id does not match issued credential")
            }
            if info.uid != uid || (!payload.uid.isEmpty && payload.uid != uid) {
                throw MobileHostFault.permissionDenied("ensure credential owner does not match current account")
            }
            do {
                try KeychainStore.set(info.composite, for: Key.credential(origin: normalizedOrigin, uid: uid))
            } catch {
                AicLog.debug("mobile host: failed to persist composite credential: \(error.localizedDescription)")
            }
            return info
        }
        throw MobileHostFault.unavailable("ensure could not produce a device credential")
    }

    private struct EnsureResponse {
        var hostID: String
        var uid: String
        var credential: String?
        var reused: Bool
    }

    private func postEnsure(origin: String, accessToken: String,
                            body: [String: Any]) async throws -> EnsureResponse {
        guard let url = URL(string: origin + "/api/nc/ensure") else {
            throw MobileHostFault.invalidArgument("invalid server origin")
        }
        var request = URLRequest(url: url)
        request.httpMethod = "POST"
        request.setValue("Bearer \(accessToken)", forHTTPHeaderField: "Authorization")
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.setValue(origin, forHTTPHeaderField: "Origin")
        request.httpBody = try JSONSerialization.data(withJSONObject: body)

        let (data, response): (Data, URLResponse)
        do {
            (data, response) = try await session.data(for: request)
        } catch {
            throw MobileHostFault.unavailable("ensure network request failed: \(error.localizedDescription)")
        }
        guard let http = response as? HTTPURLResponse else {
            throw MobileHostFault.unavailable("ensure returned non-HTTP response")
        }
        guard (200..<300).contains(http.statusCode) else {
            // 401/403 也不清用户登录态、不删本地 composite，交给重试与 AuthManager 自身刷新策略。
            AicLog.debug("mobile host ensure failed: HTTP \(http.statusCode)")
            if http.statusCode == 401 {
                throw MobileHostFault.permissionDenied("ensure unauthorized (HTTP 401)")
            }
            throw MobileHostFault.unavailable("ensure failed with HTTP \(http.statusCode)")
        }
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw MobileHostFault.unavailable("ensure response is not valid JSON")
        }
        let reused = obj["reused"] as? Bool ?? false
        let credential = obj["credential"] as? String
        return EnsureResponse(
            hostID: obj["host_id"] as? String ?? "",
            uid: obj["uid"] as? String ?? "",
            credential: credential.flatMap { $0.isEmpty ? nil : $0 },
            reused: reused
        )
    }
}
