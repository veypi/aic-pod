//
//  TabSession.swift
//  aic-pod · mobile/ios
//
//  单标签浏览器语义的持久面：按服务器 origin 与 uid 隔离保存最后站内地址与 Profile 工作副本。
//  只在新建 WKWebView 的首次加载恢复；日常布局变化仍只写网页 sessionStorage。
//

import Foundation

struct TabSessionRecord: Codable, Equatable {
    let uid: String
    let url: String
    let session: String
}

enum TabSession {
    static let maxURLLength = 8192
    static let maxSessionBytes = 4 * 1024 * 1024

    /// 校验并归一化为 pathname + search + hash；拒绝跨 origin、协议相对地址与登录/接口端点。
    static func relativePath(_ raw: String, server: URL) -> String? {
        guard !raw.isEmpty, raw.count <= maxURLLength,
              raw.rangeOfCharacter(from: CharacterSet(charactersIn: "\\ \t\r\n")) == nil else {
            return nil
        }
        let resolved: URL
        if raw.hasPrefix("/") && !raw.hasPrefix("//") {
            guard let url = URL(string: raw, relativeTo: server)?.absoluteURL else { return nil }
            resolved = url
        } else {
            guard let url = URL(string: raw),
                  url.scheme?.lowercased() == "http" || url.scheme?.lowercased() == "https" else {
                return nil
            }
            resolved = url
        }
        guard ServerOrigin.matches(resolved, server: server),
              resolved.scheme?.lowercased() == "http" || resolved.scheme?.lowercased() == "https",
              let comps = URLComponents(url: resolved, resolvingAgainstBaseURL: true) else {
            return nil
        }
        let encodedPath = comps.percentEncodedPath
        guard encodedPath.hasPrefix("/"), !encodedPath.hasPrefix("//"),
              resolved.path != "/login", resolved.path != "/logout",
              resolved.path != "/vb", !resolved.path.hasPrefix("/vb/") else {
            return nil
        }
        var out = encodedPath
        if let query = comps.percentEncodedQuery {
            out += "?" + query
        }
        if let fragment = comps.percentEncodedFragment {
            out += "#" + fragment
        }
        return out
    }

    static func validSessionPayload(_ raw: String) -> Bool {
        if raw.isEmpty { return true }
        guard raw.utf8.count <= maxSessionBytes,
              let data = raw.data(using: .utf8),
              let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              (obj["v"] as? NSNumber)?.intValue == 1 else {
            return false
        }
        return true
    }

    /// 注入 documentStart 脚本用的 JSON 字面量（不含 uid）。
    static func bootstrapJSON(_ record: TabSessionRecord?) -> String {
        guard let record else { return "null" }
        let boot: [String: String] = ["url": record.url, "session": record.session]
        guard let data = try? JSONSerialization.data(withJSONObject: boot, options: []),
              let text = String(data: data, encoding: .utf8) else {
            return "null"
        }
        return text
            .replacingOccurrences(of: "\u{2028}", with: "\\u2028")
            .replacingOccurrences(of: "\u{2029}", with: "\\u2029")
    }
}

struct TabSessionStore {
    let defaults: UserDefaults

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
    }

    private func key(for server: URL) -> String? {
        guard let origin = ServerOrigin.canonical(for: server) else { return nil }
        return "ivec.tab_session.v1.\(origin)"
    }

    func load(server: URL, uid: String?) -> TabSessionRecord? {
        guard let uid, !uid.isEmpty, let key = key(for: server),
              let data = defaults.data(forKey: key),
              let record = try? JSONDecoder().decode(TabSessionRecord.self, from: data),
              record.uid == uid,
              let path = TabSession.relativePath(record.url, server: server),
              TabSession.validSessionPayload(record.session) else {
            return nil
        }
        return TabSessionRecord(uid: record.uid, url: path, session: record.session)
    }

    func save(server: URL, uid: String, rawURL: String, session: String) {
        guard !uid.isEmpty, let key = key(for: server),
              let path = TabSession.relativePath(rawURL, server: server),
              TabSession.validSessionPayload(session) else {
            return
        }
        let record = TabSessionRecord(uid: uid, url: path, session: session)
        guard let data = try? JSONEncoder().encode(record) else { return }
        defaults.set(data, forKey: key)
    }

    func clear(server: URL) {
        guard let key = key(for: server) else { return }
        defaults.removeObject(forKey: key)
    }
}
