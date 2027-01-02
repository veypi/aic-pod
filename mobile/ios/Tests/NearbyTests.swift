//
//  NearbyTests.swift
//  aic-pod · mobile/ios
//

import Foundation

enum AuthError: Error { case notSignedIn }

@main
enum NearbyTests {

    private static func expect(_ condition: @autoclosure () throws -> Bool, _ message: String) throws {
        guard try condition() else { throw NearbyError.invalidResponse("FAILED: \(message)") }
    }

    static func main() async throws {
        try testFraming()
        try await testConfiguration()
        print("NearbyTests passed")
    }

    private static func testFraming() throws {
        let message = Data((0..<1000).map { UInt8($0 % 251) })
        let packets = try NearbyFrame.fragment(messageID: 77, message: message, maxPacketSize: 28)
        try expect(packets.count > 40, "large message must be fragmented")
        var assembler = NearbyFrameAssembler()
        var restored: Data?
        for packet in packets {
            let frame = try NearbyFrame.decode(packet)
            restored = try assembler.push(frame) ?? restored
        }
        try expect(restored == message, "fragmented message must round trip")

        let second = try NearbyFrame.decode(packets[1])
        var rejected = NearbyFrameAssembler()
        do {
            _ = try rejected.push(second)
            throw NearbyError.invalidResponse("FAILED: out-of-order frame accepted")
        } catch is NearbyWireError {}
    }

    @MainActor
    private static func testConfiguration() async throws {
        let log = RequestLog()
        URLProtocolStub.handler = { request, body in
            let path = request.url?.path ?? ""
            if path == "/api/link/ensure" {
                log.ensures.append(body)
                return ["host_id": "child-host", "host_ref": "0002", "uid": "owner"]
            }
            if path == "/api/link/issue" {
                log.issues.append(body)
                return [
                    "host_id": "child-host", "host_ref": "0002", "uid": "owner",
                    "key_id": "key-1", "version": 1, "expires_at": "2027-01-01T00:00:00Z",
                    "credential": "child-host.credential",
                ]
            }
            return ["message": "unexpected path"] // handler 只产生成功响应，这里记录失败断言
        }
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [URLProtocolStub.self]
        let session = URLSession(configuration: configuration)
        let platform = NearbyPlatformClient(server: URL(string: "https://example.com")!, session: session) { "token" }
        let channel = FakeChannel()
        let service = NearbyConfigurationService(transport: FakeTransport(channel: channel), platform: platform)
        let direct = try await service.configure(
            device: NearbyDiscoveredDevice(discoveryID: "ble-1", transport: "ble", deviceUUID: "", name: "ESP"),
            mode: "direct", lifetimeSeconds: 0, network: ["ssid": "wifi", "password": "secret"]
        )
        try expect(direct["host_id"] as? String == "child-host", "direct host identity missing")
        try expect(direct["credential"] == nil, "configure result must not return credential to the WebView")
        try expect(log.ensures.count == 1 && log.issues.count == 1, "direct must call Ensure then Issue once")
        let ensureBody = log.ensures[0]
        try expect(Set(ensureBody.keys) == Set(["device_uuid", "name", "type", "os", "parent_host_id"]),
                   "ensure body must have only the new 5 keys, got \(ensureBody)")
        try expect(ensureBody["parent_host_id"] as? String == "" && ensureBody["type"] as? String == "esp32",
                   "direct ensure fields wrong: \(ensureBody)")
        try expect(log.issues[0]["host_id"] as? String == "child-host",
                   "issue host_id wrong: \(log.issues)")
        try expect((log.issues[0]["ttl_seconds"] as? NSNumber)?.int64Value == 315_360_000,
                   "ttl_seconds=0 must default to 10 years 315360000, got \(log.issues)")
        try expect(channel.closed, "direct channel must close after apply")
        try expect(channel.lastApply?["credential"] as? String == "child-host.credential", "apply did not receive credential")
        try expect(channel.lastApply?["server_origin"] as? String == "https://example.com", "apply did not receive origin")

        let attachedChannel = FakeChannel()
        let attachedService = NearbyConfigurationService(transport: FakeTransport(channel: attachedChannel), platform: platform)
        do {
            _ = try await attachedService.configure(
                device: NearbyDiscoveredDevice(discoveryID: "ble-2", transport: "ble", deviceUUID: "", name: "Sensor"),
                mode: "attached", parentHostID: "parent-host"
            )
            try expect(false, "attached must be rejected while the execution chain is unavailable")
        } catch {
            try expect(error.localizedDescription.contains("not available"), "unexpected attached error: \(error)")
        }
        try expect(attachedChannel.lastApply == nil, "closed attached flow must not apply configuration")
        try expect(log.ensures.count == 1 && log.issues.count == 1, "closed attached flow must not Ensure or Issue")
        try expect(attachedService.attachedPresence().isEmpty, "closed attached flow must not produce ready presence")

        let badProtocolChannel = FakeChannel()
        badProtocolChannel.wrongApplyProtocol = true
        let badProtocolService = NearbyConfigurationService(
            transport: FakeTransport(channel: badProtocolChannel), platform: platform
        )
        do {
            _ = try await badProtocolService.configure(
                device: NearbyDiscoveredDevice(discoveryID: "ble-3", transport: "ble", deviceUUID: "device-1", name: "ESP"),
                mode: "direct", lifetimeSeconds: 3600, network: nil
            )
            try expect(false, "apply response with wrong outer nearby protocol must be rejected")
        } catch {
            try expect(error.localizedDescription.contains("protocol"), "unexpected protocol mismatch error: \(error)")
        }
    }
}

@MainActor
private final class FakeTransport: NearbyConfiguringTransport {
    let channel: FakeChannel
    init(channel: FakeChannel) { self.channel = channel }
    func scan(timeout: TimeInterval) async throws -> [NearbyDiscoveredDevice] { [] }
    func open(_ device: NearbyDiscoveredDevice) async throws -> NearbyConfiguringChannel { channel }
}

@MainActor
private final class FakeChannel: NearbyConfiguringChannel {
    var closed = false
    var lastApply: [String: Any]?
    var wrongApplyProtocol = false
    func close() { closed = true }
    func exchange(_ request: [String: Any]) async throws -> [String: Any] {
        switch request["op"] as? String {
        case "hello":
            return ["protocol": nearbyProtocolVersion, "device_uuid": "device-1",
                    "client_name": "ESP", "client_type": "esp32", "client_os": "esp32",
                    "client_version": "v0.9.0"]
        case "apply":
            lastApply = request
            return ["protocol": wrongApplyProtocol ? "aic/1" : nearbyProtocolVersion, "ok": true]
        case "relay":
            return ["protocol": nearbyProtocolVersion,
                    "response": ["protocol": "aic/1", "request_id": "r1", "result": ["ok": true]]]
        default:
            throw NearbyError.invalidResponse("unknown fake operation")
        }
    }
}

private final class RequestLog {
    var ensures: [[String: Any]] = []
    var issues: [[String: Any]] = []
}

private final class URLProtocolStub: URLProtocol, @unchecked Sendable {
    nonisolated(unsafe) static var handler: ((URLRequest, [String: Any]) -> [String: Any])?
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        guard let handler = Self.handler else { client?.urlProtocol(self, didFailWithError: NearbyError.unavailable("missing stub")); return }
        do {
            var bodyData = request.httpBody
            if bodyData == nil, let stream = request.httpBodyStream {
                stream.open()
                let buffer = UnsafeMutablePointer<UInt8>.allocate(capacity: 4096)
                defer { buffer.deallocate(); stream.close() }
                var data = Data()
                while stream.hasBytesAvailable {
                    let count = stream.read(buffer, maxLength: 4096)
                    if count <= 0 { break }
                    data.append(buffer, count: count)
                }
                bodyData = data
            }
            let body = bodyData.flatMap { try? JSONSerialization.jsonObject(with: $0) as? [String: Any] } ?? [:]
            let data = try JSONSerialization.data(withJSONObject: handler(request, body))
            let response = HTTPURLResponse(url: request.url!, statusCode: 200, httpVersion: nil, headerFields: ["Content-Type": "application/json"])!
            client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: data)
            client?.urlProtocolDidFinishLoading(self)
        } catch {
            client?.urlProtocol(self, didFailWithError: error)
        }
    }
    override func stopLoading() {}
}
