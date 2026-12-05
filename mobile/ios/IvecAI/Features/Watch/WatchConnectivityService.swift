//
//  WatchConnectivityService.swift
//  aic-pod · mobile/ios
//
//  iPhone 侧 Watch 控制面：快照与头像走系统同步；实时启动包只走直接 reply。
//

import Foundation
import WatchConnectivity

@MainActor
final class WatchConnectivityService: NSObject {
    private let auth: AuthManager
    private let api: WatchAPIClient
    private let broker: WatchRealtimeBroker
    private let agentSync: WatchAgentSync
    private var wcSession: WCSession?
    private var lastAccount = ""

    init(auth: AuthManager) {
        self.auth = auth
        let api = WatchAPIClient(auth: auth)
        self.api = api
        broker = WatchRealtimeBroker(auth: auth, api: api, store: WatchRealtimeStore())
        agentSync = WatchAgentSync(auth: auth, api: api, onSnapshot: { _ in }, onIcon: { _, _ in })
        super.init()
        agentSync.setHandlers(
            onSnapshot: { [weak self] snapshot in self?.publish(snapshot) },
            onIcon: { [weak self] file, metadata in self?.transferIcon(file, metadata: metadata) }
        )
    }

    func start() {
        guard WCSession.isSupported() else { return }
        let session = WCSession.default
        wcSession = session
        session.delegate = self
        session.activate()
        agentSync.refresh()
    }

    func authStateChanged() {
        let previous = lastAccount
        if let user = auth.currentUser, let origin = ServerOrigin.canonical(for: auth.server) {
            lastAccount = "\(origin)|\(user.id)"
        } else {
            lastAccount = ""
        }
        guard previous != lastAccount else { return }
        if !previous.isEmpty {
            let parts = previous.split(separator: "|", maxSplits: 1).map(String.init)
            if parts.count == 2 { broker.clearAccount(origin: parts[0], uid: parts[1]) }
        }
        agentSync.refresh()
    }

    private func publish(_ snapshot: WatchSnapshot) {
        guard let wcSession else { return }
        do {
            let message = try WatchMessage.encode(WatchMessage.snapshot, snapshot)
            try wcSession.updateApplicationContext(message)
        } catch {
            AicLog.debug("watch snapshot publish failed: \(error.localizedDescription)")
        }
    }

    private func transferIcon(_ file: URL, metadata: [String: Any]) {
        wcSession?.transferFile(file, metadata: metadata)
    }

    private func handle(_ message: [String: Any]) async -> [String: Any] {
        let type = message["type"] as? String ?? ""
        do {
            switch type {
            case WatchMessage.agentsRefresh:
                agentSync.refresh(force: true)
                return try WatchMessage.encode(WatchMessage.agentsRefresh, WatchReply.success())
            case WatchMessage.realtimeStart:
                guard let agentID = message["agent_id"] as? String,
                      let revision = message["revision"] as? String else {
                    throw WatchContractError.invalidMessage
                }
                let start = try await broker.start(
                    agentID: agentID, revision: revision,
                    expectedRevision: agentSync.snapshot.revision
                )
                return try WatchMessage.encode(
                    WatchMessage.realtimeStartReply, WatchReply.success(start)
                )
            case WatchMessage.realtimeToken:
                guard let revision = message["revision"] as? String else {
                    throw WatchContractError.invalidMessage
                }
                let token = try await broker.token(
                    revision: revision, expectedRevision: agentSync.snapshot.revision
                )
                return try WatchMessage.encode(
                    WatchMessage.realtimeTokenReply, WatchReply.refreshed(token)
                )
            default:
                throw WatchContractError.invalidMessage
            }
        } catch {
            let code = (error as? WatchPhoneError)?.replyCode ?? "invalid_message"
            let replyType = WatchMessage.replyType(for: type)
            return (try? WatchMessage.encode(replyType, WatchReply.failure(code))) ?? [
                "type": replyType,
                "payload": ["ok": false, "error": code],
            ]
        }
    }
}

extension WatchConnectivityService: WCSessionDelegate {
    nonisolated func session(_ session: WCSession,
                             activationDidCompleteWith activationState: WCSessionActivationState,
                             error: Error?) {
        Task { @MainActor [weak self] in
            guard let self else { return }
            if let error { AicLog.debug("watch activation failed: \(error.localizedDescription)") }
            self.publish(self.agentSync.snapshot)
        }
    }

    nonisolated func sessionDidBecomeInactive(_ session: WCSession) {}

    nonisolated func sessionDidDeactivate(_ session: WCSession) {
        session.activate()
    }

    nonisolated func session(_ session: WCSession,
                             didReceiveMessage message: [String: Any],
                             replyHandler: @escaping ([String: Any]) -> Void) {
        Task { @MainActor [weak self] in
            guard let self else {
                let replyType = WatchMessage.replyType(for: message["type"] as? String ?? "")
                replyHandler([
                    "type": replyType,
                    "payload": ["ok": false, "error": "phone_unreachable"],
                ])
                return
            }
            let reply = await self.handle(message)
            replyHandler(reply)
        }
    }

    nonisolated func sessionReachabilityDidChange(_ session: WCSession) {
        Task { @MainActor [weak self] in
            guard let self, session.isReachable else { return }
            self.publish(self.agentSync.snapshot)
        }
    }
}
