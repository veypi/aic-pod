//
//  ServerHistory.swift
//  aic-pod · mobile/ios
//
//  历史服务器：统一规范化完整 origin，去重并把最近使用项放在最前。
//

import Foundation

enum ServerHistory {
    static let limit = 8

    /// 设置页只保存完整 origin；路径、query、fragment 不属于服务器身份。
    static func normalize(_ url: URL) -> URL? {
        guard let canonical = ServerOrigin.canonical(for: url) else { return nil }
        return URL(string: canonical)
    }

    static func remember(_ url: URL, in history: [URL]) -> [URL] {
        guard let normalized = normalize(url) else { return history }
        let values = [normalized] + history.filter { normalize($0) != normalized }
        return Array(values.prefix(limit))
    }

    static func decode(_ raw: [String]) -> [URL] {
        var result: [URL] = []
        for value in raw {
            guard let url = URL(string: value), let normalized = normalize(url),
                  !result.contains(normalized) else { continue }
            result.append(normalized)
            if result.count == limit { break }
        }
        return result
    }
}
