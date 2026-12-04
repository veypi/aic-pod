//
//  ServerOrigin.swift
//  aic-pod · mobile/ios
//
//  平台服务器身份统一按 origin 判定：scheme + host + effective port。
//  导航白名单、桥调用来源和 Keychain 档案隔离必须使用同一份规则。
//

import Foundation

enum ServerOrigin {
    /// 规范化服务器 origin。显式默认端口与省略默认端口视为同一服务器。
    static func canonical(for url: URL) -> String? {
        guard let parts = parts(for: url) else { return nil }
        let host = parts.host.contains(":") && !parts.host.hasPrefix("[")
            ? "[\(parts.host)]"
            : parts.host
        if parts.port == defaultPort(for: parts.scheme) {
            return "\(parts.scheme)://\(host)"
        }
        return "\(parts.scheme)://\(host):\(parts.port)"
    }

    /// 站内导航只认完整 origin，不能只比较 host。
    static func matches(_ url: URL, server: URL) -> Bool {
        matches(scheme: url.scheme, host: url.host, port: url.port, server: server)
    }

    /// WKSecurityOrigin 与 URL 共用的比较入口。WebKit 对未指定端口返回 0。
    static func matches(scheme: String?, host: String?, port: Int?, server: URL) -> Bool {
        guard let expected = parts(for: server),
              let scheme = scheme?.lowercased(),
              let host = host?.lowercased(),
              let actualPort = effectivePort(port, scheme: scheme) else {
            return false
        }
        return scheme == expected.scheme && host == expected.host && actualPort == expected.port
    }

    private struct Parts {
        var scheme: String
        var host: String
        var port: Int
    }

    private static func parts(for url: URL) -> Parts? {
        guard let scheme = url.scheme?.lowercased(),
              scheme == "http" || scheme == "https",
              let host = url.host?.lowercased(), !host.isEmpty,
              let port = effectivePort(url.port, scheme: scheme) else {
            return nil
        }
        return Parts(scheme: scheme, host: host, port: port)
    }

    private static func effectivePort(_ port: Int?, scheme: String) -> Int? {
        if let port, port > 0 {
            return port
        }
        return defaultPort(for: scheme)
    }

    private static func defaultPort(for scheme: String) -> Int? {
        switch scheme {
        case "http": return 80
        case "https": return 443
        default: return nil
        }
    }
}
