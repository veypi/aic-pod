//
//  MobileHostEnsureTests.swift
//  独立 swiftc 运行：跑法见 scripts/test-mobile-host-ensure.sh。
//

import Foundation

enum InstallIdentity { static let deviceName = "Test iPhone" }

private let testUID = "0123456789abcdef0123456789abcdef"
private func futureExp() -> Int { Int(Date().addingTimeInterval(3600).timeIntervalSince1970) }

private func b64URL(_ obj: [String: Any]) -> String {
    let data = try! JSONSerialization.data(withJSONObject: obj)
    return data.base64EncodedString()
        .replacingOccurrences(of: "+", with: "-")
        .replacingOccurrences(of: "/", with: "_")
        .replacingOccurrences(of: "=", with: "")
}

private func composite(_ suffix: String, ver: Int = 3) -> (hostID: String, raw: String) {
    let hostID = testUID + suffix
    let payload = b64URL(["uid": testUID, "ver": ver, "type": "static", "exp": futureExp()])
    return (hostID, "\(hostID).h1.\(payload).sig.secret")
}

@main
enum MobileHostEnsureTests {
    private static func expect(_ cond: @autoclosure () throws -> Bool, _ msg: String) throws {
        if try !cond() { throw NSError(domain: "EnsureTest", code: 1, userInfo: [NSLocalizedDescriptionKey: "FAILED: \(msg)"]) }
    }

    static func main() async throws {
        let storageBox = StorageBox()
        let log = CallLog()
        var nextHost = composite("0001").hostID
        var issueTTLSeen: [Int64] = []
        var lastIssuedCredential = ""
        EnsureStub.handler = { request, body in
            let path = request.url!.path
            log.paths.append(path)
            log.bodies.append(body)
            log.tokens.append(request.value(forHTTPHeaderField: "Authorization") ?? "")
            if path == "/api/link/ensure" {
                return ["host_id": nextHost, "host_ref": "0001", "uid": testUID]
            }
            if path == "/api/link/issue" {
                let ttl = (body["ttl_seconds"] as? NSNumber)?.int64Value ?? -1
                issueTTLSeen.append(ttl)
                let targetHost = body["host_id"] as? String ?? nextHost
                let payload = b64URL(["uid": testUID, "ver": 3, "type": "static", "exp": futureExp()])
                lastIssuedCredential = "\(targetHost).h1.\(payload).sig.secret"
                return [
                    "host_id": targetHost, "host_ref": "0001", "uid": testUID,
                    "key_id": "k1", "version": 1, "expires_at": "2027-01-01T00:00:00Z",
                    "credential": lastIssuedCredential,
                ]
            }
            return [:]
        }

        let cfg = URLSessionConfiguration.ephemeral
        cfg.protocolClasses = [EnsureStub.self]
        let session = URLSession(configuration: cfg)
        let client = MobileHostEnsureClient(
            session: session,
            deviceName: { "Unit iPhone" },
            readSecret: { storageBox.values[$0] },
            writeSecret: { key, value in storageBox.values[key] = value }
        )
        let server = URL(string: "https://example.com/")!
        let provider: () async throws -> String = { "token-abc" }

        // 1) 本地无凭证：Ensure + Issue（ttlSeconds=0 -> 默认 315360000）
        let first = try await client.ensure(server: server, uid: testUID, ttlSeconds: 0, accessTokenProvider: provider)
        try expect(log.paths == ["/api/link/ensure", "/api/link/issue"], "first must Ensure then Issue: \(log.paths)")
        try expect(Set(log.bodies[0].keys) == Set(["device_uuid", "name", "type", "os", "parent_host_id"]),
                   "ensure keys wrong: \(log.bodies[0])")
        try expect(log.bodies[0]["name"] as? String == "Unit iPhone" && log.bodies[0]["type"] as? String == "app" &&
                   log.bodies[0]["os"] as? String == "ios", "ensure body wrong: \(log.bodies[0])")
        try expect(log.bodies[1]["host_id"] as? String == first.hostID && issueTTLSeen == [315_360_000],
                   "issue body/ttl wrong: \(issueTTLSeen)")
        try expect(log.tokens.allSatisfy { $0 == "Bearer token-abc" }, "Bearer header missing")
        let key = "mobile.host.composite.https://example.com.\(testUID)"
        try expect(storageBox.values[key] == first.composite, "composite persisted to injected store")

        // 2) 日常本地已有 Credential：只 Ensure，绝不重复 Issue
        log.paths.removeAll()
        let second = try await client.ensure(server: server, uid: testUID, accessTokenProvider: provider)
        try expect(log.paths == ["/api/link/ensure"], "second run must not Issue: \(log.paths)")
        try expect(second.composite == first.composite, "reused local composite must stay identical")

        // 3) 本地 exp 已过期：不能复用，必须重新 Issue
        nextHost = first.hostID
        log.paths.removeAll()
        let expiredPayload = b64URL(["uid": testUID, "ver": 3, "type": "static", "exp": 1])
        storageBox.values[key] = "\(first.hostID).h1.\(expiredPayload).sig.secret"
        _ = try await client.ensure(server: server, uid: testUID, accessTokenProvider: provider)
        try expect(log.paths == ["/api/link/ensure", "/api/link/issue"], "expired local must Issue")

        // 4) 显式 forceIssue：即使本地凭证未过期也强制刷新
        log.paths.removeAll()
        _ = try await client.ensure(server: server, uid: testUID, forceIssue: true, accessTokenProvider: provider)
        try expect(log.paths == ["/api/link/ensure", "/api/link/issue"], "forceIssue must bypass local reuse")

        // 5) Ensure 返回了另一个 Host：本地不匹配才重新 Issue
        let other = composite("0002")
        nextHost = other.hostID
        log.paths.removeAll()
        let third = try await client.ensure(server: server, uid: testUID, ttlSeconds: 3600, accessTokenProvider: provider)
        try expect(log.paths == ["/api/link/ensure", "/api/link/issue"], "mismatched local must Issue: \(log.paths)")
        try expect(issueTTLSeen.last == 3600 && third.hostID == other.hostID && third.composite == lastIssuedCredential,
                   "explicit ttl and new composite expected")
        print("MobileHostEnsureTests passed")
    }
}

private final class StorageBox { var values: [String: String] = [:] }
private final class CallLog {
    var paths: [String] = []
    var bodies: [[String: Any]] = []
    var tokens: [String] = []
}

private final class EnsureStub: URLProtocol, @unchecked Sendable {
    nonisolated(unsafe) static var handler: ((URLRequest, [String: Any]) -> [String: Any])?
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        var data = request.httpBody
        if data == nil, let stream = request.httpBodyStream {
            stream.open(); defer { stream.close() }
            var buf = Data()
            let ptr = UnsafeMutablePointer<UInt8>.allocate(capacity: 4096)
            defer { ptr.deallocate() }
            while stream.hasBytesAvailable {
                let n = stream.read(ptr, maxLength: 4096)
                if n <= 0 { break }
                buf.append(ptr, count: n)
            }
            data = buf
        }
        let body = data.flatMap { try? JSONSerialization.jsonObject(with: $0) as? [String: Any] } ?? [:]
        let obj = Self.handler?(request, body) ?? [:]
        let raw = try! JSONSerialization.data(withJSONObject: obj)
        let resp = HTTPURLResponse(url: request.url!, statusCode: 200, httpVersion: nil, headerFields: nil)!
        client?.urlProtocol(self, didReceive: resp, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: raw)
        client?.urlProtocolDidFinishLoading(self)
    }
    override func stopLoading() {}
}
