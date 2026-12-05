import Foundation
import WatchConnectivity

@MainActor
final class WatchAppModel: NSObject, ObservableObject {
    @Published private(set) var snapshot = WatchSnapshot.signedOut
    @Published private(set) var phoneReachable = false
    @Published private(set) var iconRevision = 0
    @Published var activeAgent: WatchAgent?
    @Published var errorMessage: String?

    let realtime = WatchRealtimeController()
    private var wcSession: WCSession?

    func start() {
        guard WCSession.isSupported() else { return }
        let session = WCSession.default
        wcSession = session
        session.delegate = self
        session.activate()
    }

    func open(_ agent: WatchAgent) {
        errorMessage = nil
        activeAgent = agent
        realtime.startProvider = { [weak self] in
            guard let self else { throw WatchBridgeError.phoneUnreachable }
            return try await self.requestStart(agent)
        }
        realtime.tokenProvider = { [weak self] in
            guard let self else { throw WatchBridgeError.phoneUnreachable }
            return try await self.requestToken()
        }
        Task { await realtime.connect() }
    }

    func closeConversation() {
        Task { await realtime.close() }
        activeAgent = nil
    }

    func refresh() {
        guard snapshot.signedIn else { return }
        wcSession?.sendMessage(["type": WatchMessage.agentsRefresh]) { [weak self] _ in
            Task { @MainActor [weak self] in self?.errorMessage = nil }
        } errorHandler: { [weak self] error in
            Task { @MainActor [weak self] in self?.errorMessage = error.localizedDescription }
        }
    }

    func iconURL(for agent: WatchAgent) -> URL {
        WatchIconStore.url(uid: snapshot.userID, agentID: agent.id)
    }

    private func requestStart(_ agent: WatchAgent) async throws -> WatchRealtimeStart {
        let reply = try await send(WatchMessage.realtimeStart, [
            "agent_id": agent.id, "revision": snapshot.revision,
        ])
        let result = try WatchMessage.decode(WatchMessage.realtimeStartReply, WatchReply.self, from: reply)
        guard result.ok, let start = result.start else {
            throw WatchBridgeError(code: result.error ?? "bad_response")
        }
        guard start.revision == snapshot.revision, start.agentID == agent.id else {
            throw WatchBridgeError.staleRevision
        }
        return start
    }

    /// 令牌续期：access token 约 15 分钟过期，长会话下载音频分段前要换新的。
    private func requestToken() async throws -> WatchTokenRefresh {
        let reply = try await send(WatchMessage.realtimeToken, ["revision": snapshot.revision])
        let result = try WatchMessage.decode(WatchMessage.realtimeTokenReply, WatchReply.self, from: reply)
        guard result.ok, let token = result.token else {
            throw WatchBridgeError(code: result.error ?? "bad_response")
        }
        guard token.revision == snapshot.revision else { throw WatchBridgeError.staleRevision }
        return token
    }

    private func send(_ type: String, _ payload: [String: Any]) async throws -> [String: Any] {
        guard let session = wcSession, session.isReachable else { throw WatchBridgeError.phoneUnreachable }
        var message = payload
        message["type"] = type
        return try await withCheckedThrowingContinuation { continuation in
            session.sendMessage(message) { reply in
                continuation.resume(returning: reply)
            } errorHandler: { error in
                continuation.resume(throwing: error)
            }
        }
    }

    private func receive(_ next: WatchSnapshot) {
        let accountChanged = next.revision != snapshot.revision
        if accountChanged {
            let oldUID = snapshot.userID
            Task { await realtime.close() }
            activeAgent = nil
            WatchIconStore.clear(uid: oldUID)
        }
        snapshot = next
        if let activeAgent, !next.agents.contains(where: { $0.id == activeAgent.id }) {
            Task { await realtime.close() }
            self.activeAgent = nil
        }
    }

    private func finishIcon(_ outcome: WatchIconStore.Outcome) {
        switch outcome {
        case .installed(let uid) where uid == snapshot.userID:
            iconRevision += 1
        case .failed(let message):
            errorMessage = message
        case .installed, .ignored:
            break
        }
    }
}

extension WatchAppModel: WCSessionDelegate {
    nonisolated func session(_ session: WCSession,
                             activationDidCompleteWith activationState: WCSessionActivationState,
                             error: Error?) {
        Task { @MainActor [weak self] in
            self?.phoneReachable = session.isReachable
            if let error { self?.errorMessage = error.localizedDescription }
        }
    }

    nonisolated func sessionReachabilityDidChange(_ session: WCSession) {
        Task { @MainActor [weak self] in self?.phoneReachable = session.isReachable }
    }

    nonisolated func session(_ session: WCSession,
                             didReceiveApplicationContext applicationContext: [String: Any]) {
        Task { @MainActor [weak self] in
            guard let self else { return }
            do {
                let snapshot = try WatchMessage.decode(WatchMessage.snapshot, WatchSnapshot.self, from: applicationContext)
                self.receive(snapshot)
            } catch {
                self.errorMessage = error.localizedDescription
            }
        }
    }

    nonisolated func session(_ session: WCSession, didReceive file: WCSessionFile) {
        // 必须同步落盘：回调返回后系统就删掉 inbox 里的文件。
        let outcome = WatchIconStore.receive(file)
        Task { @MainActor [weak self] in
            self?.finishIcon(outcome)
        }
    }
}

enum WatchBridgeError: LocalizedError {
    case phoneUnreachable
    case staleRevision
    case authRequired
    case agentUnavailable
    case server(String)

    init(code: String) {
        switch code {
        case "phone_unreachable": self = .phoneUnreachable
        case "stale_revision": self = .staleRevision
        case "auth_required": self = .authRequired
        case "agent_unavailable": self = .agentUnavailable
        default: self = .server(code)
        }
    }

    var errorDescription: String? {
        switch self {
        case .phoneUnreachable: return WatchL10n.text("watch.phone_unreachable")
        case .staleRevision: return WatchL10n.text("watch.stale_revision")
        case .authRequired: return WatchL10n.text("watch.login_required")
        case .agentUnavailable: return WatchL10n.text("watch.agent_unavailable")
        case let .server(code): return code
        }
    }
}
