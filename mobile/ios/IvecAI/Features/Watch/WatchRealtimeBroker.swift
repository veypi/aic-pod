//
//  WatchRealtimeBroker.swift
//  aic-pod · mobile/ios
//
//  iPhone 是实时会话的唯一管理者：校验账号代次、复用/创建会话、取最新 token。
//  同一个 Agent 的并发 start 共用一次准备过程，避免重复建会话。
//

import Foundation

@MainActor
final class WatchRealtimeBroker {
    private let auth: AuthManager
    private let api: WatchAPIClient
    private let store: WatchRealtimeStore
    private var tasks: [String: Task<WatchRealtimeStart, Error>] = [:]

    init(auth: AuthManager, api: WatchAPIClient, store: WatchRealtimeStore) {
        self.auth = auth
        self.api = api
        self.store = store
    }

    func start(agentID: String, revision: String, expectedRevision: String) async throws -> WatchRealtimeStart {
        guard auth.isSignedIn, let user = auth.currentUser else { throw WatchPhoneError.authRequired }
        guard revision == expectedRevision else { throw WatchPhoneError.staleRevision }
        let taskKey = expectedRevision + "|" + agentID
        if let task = tasks[taskKey] { return try await task.value }
        let task = Task<WatchRealtimeStart, Error> { [weak self] in
            guard let self else { throw WatchPhoneError.badResponse }
            return try await self.prepare(agentID: agentID, uid: user.id, revision: expectedRevision)
        }
        tasks[taskKey] = task
        do {
            let value = try await task.value
            tasks[taskKey] = nil
            return value
        } catch {
            tasks[taskKey] = nil
            throw error
        }
    }

    func clearAccount(origin: String, uid: String) {
        store.clearAccount(origin: origin, uid: uid)
    }

    /// 令牌续期：不碰会话、不进缓存，只取当前账号的最新 access token。
    /// 账号或服务器在等待期间变了就作废——不能把新账号的令牌发给旧账号的 Watch。
    func token(revision: String, expectedRevision: String) async throws -> WatchTokenRefresh {
        guard auth.isSignedIn, auth.currentUser != nil else { throw WatchPhoneError.authRequired }
        guard revision == expectedRevision else { throw WatchPhoneError.staleRevision }
        let token = try await auth.accessToken()
        guard currentRevision == revision else { throw WatchPhoneError.staleRevision }
        return WatchTokenRefresh(
            revision: revision, accessToken: token,
            accessTokenExpiresAt: auth.state.expiresAt.timeIntervalSince1970
        )
    }

    private var currentRevision: String? {
        guard let user = auth.currentUser, let origin = ServerOrigin.canonical(for: auth.server) else {
            return nil
        }
        return "\(origin)|\(user.id)"
    }

    private func prepare(agentID: String, uid: String, revision: String) async throws -> WatchRealtimeStart {
        guard let origin = ServerOrigin.canonical(for: auth.server) else { throw WatchPhoneError.badResponse }
        let cached = store.sessionID(origin: origin, uid: uid, agentID: agentID)
        let agents = try await api.fetchAgents()
        guard let record = agents.first(where: { $0.agent.id == agentID }) else {
            store.remove(origin: origin, uid: uid, agentID: agentID)
            throw WatchPhoneError.agentUnavailable
        }
        let realtime = try await api.prepareRealtime(
            agentID: agentID, model: record.agent.model, cachedSessionID: cached
        )
        guard realtime.driver == "chat" else { throw WatchPhoneError.unsupportedDriver(realtime.driver) }
        guard let current = auth.currentUser, current.id == uid,
              ServerOrigin.canonical(for: auth.server) == origin else {
            store.remove(origin: origin, uid: uid, agentID: agentID)
            throw WatchPhoneError.staleRevision
        }
        let token = try await auth.accessToken()
        guard auth.currentUser?.id == uid,
              ServerOrigin.canonical(for: auth.server) == origin else {
            store.remove(origin: origin, uid: uid, agentID: agentID)
            throw WatchPhoneError.staleRevision
        }
        try store.save(origin: origin, uid: uid, agentID: agentID, sessionID: realtime.id)
        return WatchRealtimeStart(
            revision: revision, agentID: agentID, sessionID: realtime.id,
            server: origin, accessToken: token,
            accessTokenExpiresAt: auth.state.expiresAt.timeIntervalSince1970,
            driver: realtime.driver, sampleRate: 16000
        )
    }
}
