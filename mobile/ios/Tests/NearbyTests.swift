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
        URLProtocolStub.handler = { request, body in
            _ = request
            let attached = !(body["parent_host_id"] as? String ?? "").isEmpty
            return [
                "host_id": "child-host", "host_ref": "0002", "uid": "owner",
                "credential": attached ? "" : "child-host.credential",
                "reused": false,
            ]
        }
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [URLProtocolStub.self]
        let session = URLSession(configuration: configuration)
        let platform = NearbyPlatformClient(server: URL(string: "https://example.com")!, session: session) { "token" }
        let channel = FakeChannel()
        let service = NearbyConfigurationService(transport: FakeTransport(channel: channel), platform: platform)
        let direct = try await service.configure(
            device: NearbyDiscoveredDevice(discoveryID: "ble-1", transport: "ble", deviceUUID: "", name: "ESP"),
            mode: "direct", lifetimeSeconds: 3600, network: ["ssid": "wifi", "password": "secret"]
        )
        try expect(direct["credential"] as? String == "child-host.credential", "direct credential missing")
        try expect(channel.closed, "direct channel must close after apply")
        try expect(channel.lastApply?["credential"] as? String == "child-host.credential", "apply did not receive credential")
        try expect(channel.lastApply?["server_origin"] as? String == "https://example.com", "apply did not receive origin")

        let attachedChannel = FakeChannel()
        let attachedService = NearbyConfigurationService(transport: FakeTransport(channel: attachedChannel), platform: platform)
        _ = try await attachedService.configure(
            device: NearbyDiscoveredDevice(discoveryID: "ble-2", transport: "ble", deviceUUID: "", name: "Sensor"),
            mode: "attached", parentHostID: "parent-host"
        )
        try expect(!attachedChannel.closed, "attached channel must stay open")
        let response = try await attachedService.relay(["host_id": "child-host", "request": ["request_id": "r1"]])
        try expect(response["request_id"] as? String == "r1", "attached relay response mismatch")
        attachedService.closeAll()
        try expect(attachedChannel.closed, "closeAll must close attached channels")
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
    func close() { closed = true }
    func exchange(_ request: [String: Any]) async throws -> [String: Any] {
        switch request["op"] as? String {
        case "hello":
            return ["protocol": nearbyProtocolVersion, "device_uuid": "device-1",
                    "client_name": "ESP", "client_type": "esp32", "client_os": "esp32"]
        case "apply":
            lastApply = request
            return ["ok": true]
        case "relay":
            return ["protocol": "hosts_nats/3", "request_id": "r1", "result": ["ok": true]]
        default:
            throw NearbyError.invalidResponse("unknown fake operation")
        }
    }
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
