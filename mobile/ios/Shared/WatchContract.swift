//
//  WatchContract.swift
//  aic-pod · mobile/ios
//
//  iPhone 与 Watch 的唯一通信契约。
//  applicationContext 只携带非敏感快照；access token 仅出现在实时会话 start
//  与令牌续期请求的直接 reply 中，绝不进入持久化上下文或头像文件 metadata。
//

import Foundation

struct WatchAgent: Codable, Equatable, Identifiable {
    var id: String
    var name: String
    var model: String
    var iconVersion: String
}

struct WatchSnapshot: Codable, Equatable {
    var version: Int = 1
    /// 账号身份：origin + uid。只有它变化才必须中断当前对话。
    var revision: String
    /// Agent 列表代次。普通列表刷新不应该打断当前对话。
    var agentsRevision: Int
    var signedIn: Bool
    var userID: String
    var agents: [WatchAgent]
    var syncError: String?

    static let signedOut = WatchSnapshot(
        revision: "signed-out", agentsRevision: 0,
        signedIn: false, userID: "", agents: [], syncError: nil
    )
}

struct WatchRealtimeStart: Codable, Equatable {
    var version: Int = 1
    var revision: String
    var agentID: String
    var sessionID: String
    var server: String
    var accessToken: String
    var accessTokenExpiresAt: TimeInterval
    var driver: String
    var sampleRate: Int
}

/// 音频分段下载用的令牌续期：access token 约 15 分钟过期，长会话必须能续。
struct WatchTokenRefresh: Codable, Equatable {
    var revision: String
    var accessToken: String
    var accessTokenExpiresAt: TimeInterval
}

struct WatchReply: Codable, Equatable {
    var ok: Bool
    var error: String?
    var start: WatchRealtimeStart?
    var token: WatchTokenRefresh?

    static func success(_ start: WatchRealtimeStart? = nil) -> WatchReply {
        WatchReply(ok: true, error: nil, start: start, token: nil)
    }

    static func refreshed(_ token: WatchTokenRefresh) -> WatchReply {
        WatchReply(ok: true, error: nil, start: nil, token: token)
    }

    static func failure(_ error: String) -> WatchReply {
        WatchReply(ok: false, error: error, start: nil, token: nil)
    }
}

enum WatchMessage {
    static let snapshot = "watch.snapshot"
    static let agentIcon = "watch.agent.icon"
    static let agentsRefresh = "watch.agents.refresh"
    static let realtimeStart = "watch.realtime.start"
    static let realtimeStartReply = "watch.realtime.start.reply"
    static let realtimeToken = "watch.realtime.token"
    static let realtimeTokenReply = "watch.realtime.token.reply"

    /// 请求对应的回执类型；失败回执也用它，调用方只按回执类型解码。
    static func replyType(for request: String) -> String {
        switch request {
        case realtimeStart: return realtimeStartReply
        case realtimeToken: return realtimeTokenReply
        default: return request
        }
    }

    static func encode<T: Encodable>(_ type: String, _ value: T) throws -> [String: Any] {
        let data = try JSONEncoder().encode(value)
        let payload = try JSONSerialization.jsonObject(with: data)
        return ["type": type, "payload": payload]
    }

    static func decode<T: Decodable>(_ type: String, _ expected: T.Type,
                                     from message: [String: Any]) throws -> T {
        guard message["type"] as? String == type, let payload = message["payload"] else {
            throw WatchContractError.invalidMessage
        }
        let data = try JSONSerialization.data(withJSONObject: payload)
        return try JSONDecoder().decode(T.self, from: data)
    }
}

enum WatchContractError: LocalizedError {
    case invalidMessage

    var errorDescription: String? { "Watch 通信消息格式无效。" }
}
