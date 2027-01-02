//
//  NearbyConfigurationService.swift
//  aic-pod · mobile/ios
//
//  iOS 统一近场能力：同一 Transport/Channel 完成发现、证明、配置与附属中继。
//

import Foundation

let nearbyProtocolVersion = "aic_nearby/1"
let nearbyToolProtocol = "aic/1"

enum NearbyError: LocalizedError {
    case unavailable(String)
    case invalidResponse(String)
    case rejected(String)

    var errorDescription: String? {
        switch self {
        case let .unavailable(message), let .invalidResponse(message), let .rejected(message): return message
        }
    }
}

struct NearbyDiscoveredDevice {
    var discoveryID: String
    var transport: String
    var deviceUUID: String
    var name: String

    var dictionary: [String: Any] {
        [
            "discovery_id": discoveryID,
            "transport": transport,
            "device_uuid": deviceUUID,
            "name": name,
        ]
    }
}

@MainActor
protocol NearbyConfiguringChannel: AnyObject {
    func exchange(_ request: [String: Any]) async throws -> [String: Any]
    func close()
}

@MainActor
protocol NearbyConfiguringTransport: AnyObject {
    func scan(timeout: TimeInterval) async throws -> [NearbyDiscoveredDevice]
    func open(_ device: NearbyDiscoveredDevice) async throws -> NearbyConfiguringChannel
}

@MainActor
final class NearbyPlatformClient {
    let server: URL
    let accessToken: () async throws -> String
    private let session: URLSession

    init(server: URL, session: URLSession = .shared, accessToken: @escaping () async throws -> String) {
        self.server = server
        self.session = session
        self.accessToken = accessToken
    }

    private var origin: String {
        let value = ServerOrigin.canonical(for: server) ?? server.absoluteString
        return value.hasSuffix("/") ? String(value.dropLast()) : value
    }

    func using(server: URL) -> NearbyPlatformClient {
        NearbyPlatformClient(server: server, session: session, accessToken: accessToken)
    }

    func ensure(_ body: [String: Any]) async throws -> [String: Any] {
        try await post(path: "/api/link/ensure", body: body)
    }

    func issue(_ body: [String: Any]) async throws -> [String: Any] {
        try await post(path: "/api/link/issue", body: body)
    }

    private func post(path: String, body: [String: Any]) async throws -> [String: Any] {
        guard let url = URL(string: origin + path) else {
            throw NearbyError.unavailable("invalid nearby platform origin")
        }
        let token = try await accessToken()
        guard !token.isEmpty else { throw AuthError.notSignedIn }
        var request = URLRequest(url: url)
        request.httpMethod = "POST"
        request.httpBody = try JSONSerialization.data(withJSONObject: body)
        request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        request.setValue(origin, forHTTPHeaderField: "Origin")
        let (data, response) = try await session.data(for: request)
        guard let http = response as? HTTPURLResponse else {
            throw NearbyError.unavailable("nearby platform returned a non-HTTP response")
        }
        let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any]
        guard (200..<300).contains(http.statusCode) else {
            let message = object?["message"] as? String ?? "HTTP \(http.statusCode)"
            throw NearbyError.rejected(message)
        }
        guard let object else {
            throw NearbyError.invalidResponse("nearby platform returned invalid JSON")
        }
        return object
    }
}

@MainActor
final class NearbyConfigurationService {
    private let transport: NearbyConfiguringTransport
    private let platform: NearbyPlatformClient
    private var attachedChannels: [String: NearbyConfiguringChannel] = [:]
    private var attachedCaps: [String: [String: Any]] = [:]
    private var attachedStates: [String: String] = [:]

    init(transport: NearbyConfiguringTransport, platform: NearbyPlatformClient) {
        self.transport = transport
        self.platform = platform
    }

    func scan(timeout: TimeInterval = 5) async throws -> [[String: Any]] {
        try await transport.scan(timeout: timeout).map(\.dictionary)
    }

    func configure(device: NearbyDiscoveredDevice,
                   mode: String,
                   parentHostID: String = "",
                   lifetimeSeconds: Int64 = 0,
                   serverOrigin: String = "",
                   network: [String: String]? = nil) async throws -> [String: Any] {
        if mode == "attached" {
            throw NearbyError.unavailable("attached devices are not available")
        }
        guard mode == "direct" else {
            throw NearbyError.unavailable("invalid nearby configuration mode")
        }
        guard lifetimeSeconds >= 0, parentHostID.isEmpty else {
            throw NearbyError.unavailable("invalid direct device lifetime or relay parent")
        }
        let requestedOrigin = serverOrigin.trimmingCharacters(in: .whitespacesAndNewlines)
        let originURL: URL
        if requestedOrigin.isEmpty {
            originURL = platform.server
        } else {
            guard let parsed = URL(string: requestedOrigin) else {
                throw NearbyError.unavailable("invalid nearby server origin")
            }
            originURL = parsed
        }
        guard let components = URLComponents(url: originURL, resolvingAgainstBaseURL: false),
              let scheme = components.scheme, ["http", "https"].contains(scheme),
              components.host != nil, components.user == nil, components.password == nil,
              components.query == nil, components.fragment == nil else {
            throw NearbyError.unavailable("nearby server origin must be an http(s) URL without credentials, query or fragment")
        }
        let targetPlatform = platform.using(server: originURL)
        let origin = ServerOrigin.canonical(for: originURL) ?? originURL.absoluteString
        let channel = try await transport.open(device)
        defer { channel.close() }

        let hello = try await channel.exchange(["protocol": nearbyProtocolVersion, "op": "hello"])
        guard hello["protocol"] as? String == nearbyProtocolVersion,
              let deviceUUID = hello["device_uuid"] as? String, !deviceUUID.isEmpty else {
            throw NearbyError.invalidResponse("invalid nearby hello response")
        }
        if !device.deviceUUID.isEmpty, device.deviceUUID != deviceUUID {
            throw NearbyError.invalidResponse("nearby device identity changed after discovery")
        }
        var configured = try await targetPlatform.ensure([
            "device_uuid": deviceUUID,
            "name": hello["client_name"] as? String ?? device.name,
            "type": hello["client_type"] as? String ?? "device",
            "os": hello["client_os"] as? String ?? "",
            "parent_host_id": mode == "attached" ? parentHostID : "",
        ])
        guard let hostID = configured["host_id"] as? String, !hostID.isEmpty,
              let uid = configured["uid"] as? String, !uid.isEmpty else {
            throw NearbyError.invalidResponse("platform ensure returned an invalid host")
        }
        var credential = ""
        if mode == "direct" {
            // ttl_seconds=0 表示客户端默认 10 年期限，不是派生模式。
            let ttlSeconds = lifetimeSeconds == 0 ? 315_360_000 : lifetimeSeconds
            let issued = try await targetPlatform.issue(["host_id": hostID, "ttl_seconds": ttlSeconds])
            guard let issuedHostID = issued["host_id"] as? String,
                  issuedHostID.isEmpty || issuedHostID == hostID,
                  let issuedCredential = issued["credential"] as? String, !issuedCredential.isEmpty,
                  issuedCredential.hasPrefix(hostID + ".") else {
                throw NearbyError.invalidResponse("platform issue returned an invalid device credential")
            }
            credential = issuedCredential
        }
        let applied = try await channel.exchange([
            "protocol": nearbyProtocolVersion,
            "op": "apply",
            "server_origin": origin,
            "credential": credential,
            "parent_host_id": parentHostID,
            "network": network ?? [:],
        ])
        guard applied["protocol"] as? String == nearbyProtocolVersion else {
            throw NearbyError.invalidResponse("invalid nearby apply response protocol")
        }
        guard applied["ok"] as? Bool == true else {
            throw NearbyError.rejected("device rejected nearby configuration")
        }
        configured["mode"] = mode
        configured["parent_host_id"] = parentHostID
        return configured
    }

    /// 只返回当前真实 attached Relay 表中的通道状态，供父客户端 presence 上报。
    func attachedPresence() -> [[String: Any]] {
        attachedChannels.keys.sorted().map { hostID in
            [
                "host_id": hostID,
                "state": attachedStates[hostID] ?? "ready",
                "caps": attachedCaps[hostID] ?? Self.makeAttachedCaps(hostID: hostID, hello: [:]),
            ]
        }
    }

    private static func makeAttachedCaps(hostID: String, hello: [String: Any]) -> [String: Any] {
        var caps: [String: Any] = [
            "host_id": hostID,
            "tool_protocols": [nearbyToolProtocol],
            "client_version": (hello["client_version"] as? String) ?? (hello["version"] as? String) ?? "",
            "device_type": hello["client_type"] as? String ?? "device",
            "hostname": (hello["hostname"] as? String) ?? (hello["client_name"] as? String) ?? "",
            "fs": ["actions": [String]()],
        ]
        if let deviceInfo = hello["device_info"] as? [String: Any] {
            caps["device_info"] = deviceInfo
        } else if let os = hello["client_os"] as? String, !os.isEmpty {
            caps["device_info"] = ["os": os]
        }
        return caps
    }

    /// JS Host 已验签的 relay 请求经这里发给实际子设备。
    func relay(_ envelope: [String: Any]) async throws -> [String: Any] {
        guard let hostID = envelope["host_id"] as? String,
              let channel = attachedChannels[hostID] else {
            throw NearbyError.unavailable("attached device is not connected to this parent")
        }
        let outer = try await channel.exchange([
            "protocol": nearbyProtocolVersion,
            "op": "relay",
            "nats_request": envelope,
        ])
        guard outer["protocol"] as? String == nearbyProtocolVersion,
              let inner = outer["response"] as? [String: Any] else {
            throw NearbyError.invalidResponse("invalid nearby relay response envelope")
        }
        // 原生桥对 JS 返回内层工具 Response；JS 会继续校验内层 ToolProtocol 与 request_id。
        return inner
    }

    func detach(hostID: String) {
        attachedChannels.removeValue(forKey: hostID)?.close()
        attachedCaps.removeValue(forKey: hostID)
        attachedStates.removeValue(forKey: hostID)
    }

    func closeAll() {
        let channels = attachedChannels
        attachedChannels.removeAll()
        attachedCaps.removeAll()
        attachedStates.removeAll()
        for channel in channels.values { channel.close() }
    }
}
