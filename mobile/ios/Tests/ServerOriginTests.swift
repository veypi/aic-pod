import Foundation

@main
enum ServerOriginTests {
    private static var count = 0

    private static func expect(_ condition: @autoclosure () -> Bool, _ message: String) {
        count += 1
        precondition(condition(), message)
    }

    private static func url(_ value: String) -> URL {
        guard let url = URL(string: value) else {
            preconditionFailure("invalid test URL: \(value)")
        }
        return url
    }

    static func main() {
        let https = url("https://Example.com")
        expect(ServerOrigin.canonical(for: https) == "https://example.com", "host/scheme should normalize")
        expect(ServerOrigin.canonical(for: url("https://example.com:443/u")) == "https://example.com",
               "explicit default port should normalize")
        expect(ServerOrigin.canonical(for: url("http://localhost:4000")) == "http://localhost:4000",
               "non-default port must be retained")

        expect(ServerOrigin.matches(url("https://example.com/u"), server: https), "same origin path is allowed")
        expect(ServerOrigin.matches(url("https://example.com:443/fs"), server: https),
               "explicit default port is the same origin")
        expect(!ServerOrigin.matches(url("http://example.com/u"), server: https), "scheme mismatch must fail")
        expect(!ServerOrigin.matches(url("https://example.com:444/u"), server: https), "port mismatch must fail")
        expect(!ServerOrigin.matches(url("https://example.com.evil.test/u"), server: https),
               "host suffix must fail")
        expect(!ServerOrigin.matches(url("https://sub.example.com/u"), server: https),
               "subdomain is a different origin")

        expect(ServerOrigin.matches(scheme: "HTTPS", host: "EXAMPLE.COM", port: 0, server: https),
               "WebKit zero port should use the scheme default")
        expect(ServerOrigin.matches(scheme: "https", host: "example.com", port: 443, server: https),
               "WebKit explicit default port should match")
        expect(!ServerOrigin.matches(scheme: "https", host: "example.com", port: 4002, server: https),
               "WebKit non-default port mismatch must fail")
        expect(!ServerOrigin.matches(scheme: nil, host: "example.com", port: 443, server: https),
               "missing scheme must fail closed")
        expect(!ServerOrigin.matches(scheme: "https", host: nil, port: 443, server: https),
               "missing host must fail closed")

        let local4000 = url("http://localhost:4000")
        let local4002 = url("http://localhost:4002")
        expect(ServerOrigin.canonical(for: local4000) != ServerOrigin.canonical(for: local4002),
               "different local service ports must use different archive identities")
        expect(ServerOrigin.canonical(for: local4000) != ServerOrigin.canonical(for: url("https://localhost:4000")),
               "different schemes must use different archive identities")
        expect(ServerOrigin.canonical(for: url("https://[::1]:443")) == "https://[::1]",
               "IPv6 origin should remain valid")

        // 历史服务器：规范 origin、去重、最近使用优先，最多 8 项。
        expect(ServerHistory.normalize(url("HTTPS://Example.com:443/u?x=1")) == url("https://example.com"),
               "history must strip paths and normalize default ports")
        let first = url("http://localhost:4000")
        let second = url("http://localhost:4002")
        var history = ServerHistory.remember(first, in: [])
        history = ServerHistory.remember(second, in: history)
        history = ServerHistory.remember(first, in: history)
        expect(history == [first, second], "selecting an old server must move it to the front without duplication")
        expect(ServerHistory.decode(["https://Example.com:443/u", "https://example.com", "bad"]) == [url("https://example.com")],
               "stored history must discard invalid and duplicate entries")
        let many = (1...12).map { url("http://localhost:\(4000 + $0)") }
        expect(ServerHistory.remember(first, in: many).count == ServerHistory.limit,
               "history must stay bounded")

        // 恢复门禁：过期和 30 秒内临期都先刷新，充分有效的 access 才能直接进工作区。
        let now = Date()
        let fresh = AuthCredentials(accessToken: "a", refreshToken: "r", accessCookieName: "access",
                                    refreshCookieName: "refresh", user: AuthUser(id: String(repeating: "a", count: 32)),
                                    expiresAt: now.addingTimeInterval(120), sessionExpiryCookie: nil)
        expect(!fresh.needsRefresh(at: now), "fresh access must not force a refresh")
        expect(fresh.needsRefresh(at: now.addingTimeInterval(100)), "near-expiry access must refresh before workspace load")
        expect(fresh.needsRefresh(at: now.addingTimeInterval(121)), "expired access must refresh before workspace load")

        // 原生请求必须声明与服务器一致的 Origin（refresh 的同源校验），调用方不能覆盖。
        let refresh = try! AuthRequest.make(server: url("http://localhost:4000"), path: "/vb/api/auth/refresh",
                                            method: "POST", body: [:],
                                            headers: ["Cookie": "vb_refresh=r", "Origin": "https://evil.test"])
        expect(refresh.url?.absoluteString == "http://localhost:4000/vb/api/auth/refresh",
               "request URL must stay on the server origin")
        expect(refresh.httpMethod == "POST", "method must be preserved")
        expect(refresh.value(forHTTPHeaderField: "Origin") == "http://localhost:4000",
               "Origin must match the server and must not be overridable")
        expect(refresh.value(forHTTPHeaderField: "Cookie") == "vb_refresh=r", "caller headers must be kept")
        expect(refresh.value(forHTTPHeaderField: "Content-Type") == "application/json", "JSON body must be declared")
        let config = try! AuthRequest.make(server: url("https://Example.com:443"), path: "/vb/api/config",
                                           method: "GET", body: nil, headers: [:])
        expect(config.value(forHTTPHeaderField: "Origin") == "https://example.com",
               "default port must be dropped from Origin")
        expect(config.httpBody == nil, "request without body must not carry one")

        print("ServerOriginTests: \(count) passed")
    }
}
