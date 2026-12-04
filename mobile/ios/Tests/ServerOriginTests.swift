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

        print("ServerOriginTests: \(count) passed")
    }
}
