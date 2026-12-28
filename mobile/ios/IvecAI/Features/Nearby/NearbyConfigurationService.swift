//
//  NearbyConfigurationService.swift
//  aic-pod · mobile/ios
//
//  iOS 统一近场能力：同一 Transport/Channel 完成发现、证明、配置与附属中继。
//

import Foundation

let nearbyProtocolVersion = "hosts_nearby/1"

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

    func ensure(_ body: [String: Any]) async throws -> [String: Any] {
        try await post(path: "/api/nc/ensure", body: body)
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
                   network: [String: String]? = nil) async throws -> [String: Any] {
        guard mode == "direct" || mode == "attached" else {
            throw NearbyError.unavailable("invalid nearby configuration mode")
        }
        if lifetimeSeconds < 0 || (mode == "direct" && !parentHostID.isEmpty) {
            throw NearbyError.unavailable("invalid direct device lifetime or relay parent")
        }
        if mode == "attached", lifetimeSeconds != 0 || parentHostID.isEmpty {
            throw NearbyError.unavailable("attached device requires a relay parent and no key lifetime")
        }
        let channel = try await transport.open(device)
        var keepOpen = false
        defer { if !keepOpen { channel.close() } }

        let hello = try await channel.exchange(["protocol": nearbyProtocolVersion, "op": "hello"])
        guard hello["protocol"] as? String == nearbyProtocolVersion,
              let deviceUUID = hello["device_uuid"] as? String, !deviceUUID.isEmpty else {
            throw NearbyError.invalidResponse("invalid nearby hello response")
        }
        if !device.deviceUUID.isEmpty, device.deviceUUID != deviceUUID {
            throw NearbyError.invalidResponse("nearby device identity changed after discovery")
        }
        var configured = try await platform.ensure([
            "device_uuid": deviceUUID,
            "client_id": deviceUUID,
            "client_name": hello["client_name"] as? String ?? device.name,
            "client_type": hello["client_type"] as? String ?? "device",
            "client_os": hello["client_os"] as? String ?? "",
            "credential": "",
            "lifetime_seconds": lifetimeSeconds,
            "parent_host_id": parentHostID,
        ])
        guard let hostID = configured["host_id"] as? String, !hostID.isEmpty,
              let uid = configured["uid"] as? String, !uid.isEmpty,
              configured["reused"] as? Bool != true else {
            throw NearbyError.invalidResponse("platform ensure returned an invalid device connection")
        }
        let credential = configured["credential"] as? String ?? ""
        if mode == "direct", credential.isEmpty {
            throw NearbyError.invalidResponse("direct device ensure is missing its device credential")
        }
        if mode == "attached", !credential.isEmpty {
            throw NearbyError.invalidResponse("attached device must not receive a platform credential")
        }
        let origin = ServerOrigin.canonical(for: platform.server) ?? platform.server.absoluteString
        let applied = try await channel.exchange([
            "protocol": nearbyProtocolVersion,
            "op": "apply",
            "server_origin": origin,
            "credential": credential,
            "parent_host_id": parentHostID,
            "network": network ?? [:],
        ])
        guard applied["ok"] as? Bool == true else {
            throw NearbyError.rejected("device rejected nearby configuration")
        }
        if mode == "attached" {
            if let previous = attachedChannels[hostID], previous !== channel {
                previous.close()
            }
            attachedChannels[hostID] = channel
            keepOpen = true
        }
        configured["mode"] = mode
        configured["parent_host_id"] = parentHostID
        return configured
    }

    /// JS Host 已验签的 relay 请求经这里发给实际子设备。
    func relay(_ envelope: [String: Any]) async throws -> [String: Any] {
        guard let hostID = envelope["host_id"] as? String,
              let channel = attachedChannels[hostID] else {
            throw NearbyError.unavailable("attached device is not connected to this parent")
        }
        return try await channel.exchange([
            "protocol": nearbyProtocolVersion,
            "op": "relay",
            "nats_request": envelope,
        ])
    }

    func detach(hostID: String) {
        attachedChannels.removeValue(forKey: hostID)?.close()
    }

    func closeAll() {
        let channels = attachedChannels
        attachedChannels.removeAll()
        for channel in channels.values { channel.close() }
    }
}
