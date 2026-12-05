//
//  WatchAgentSync.swift
//  aic-pod · mobile/ios
//
//  拉取 Agent、生成非敏感快照，并把缩略头像交给 WatchConnectivity 传输。
//

import Foundation
import UIKit

@MainActor
final class WatchAgentSync {
    private let auth: AuthManager
    private let api: WatchAPIClient
    private var onSnapshot: (WatchSnapshot) -> Void
    private var onIcon: (URL, [String: Any]) -> Void

    private var task: Task<Void, Never>?
    private var generation = 0
    private var agentsRevision = 0
    private var loadedRevision = ""
    private(set) var snapshot = WatchSnapshot.signedOut

    init(auth: AuthManager, api: WatchAPIClient,
         onSnapshot: @escaping (WatchSnapshot) -> Void,
         onIcon: @escaping (URL, [String: Any]) -> Void) {
        self.auth = auth
        self.api = api
        self.onSnapshot = onSnapshot
        self.onIcon = onIcon
    }

    func setHandlers(onSnapshot: @escaping (WatchSnapshot) -> Void,
                     onIcon: @escaping (URL, [String: Any]) -> Void) {
        self.onSnapshot = onSnapshot
        self.onIcon = onIcon
    }

    func refresh(force: Bool = false) {
        generation += 1
        let serial = generation
        task?.cancel()
        task = Task { [weak self] in
            guard let self else { return }
            await self.run(serial: serial, force: force)
        }
    }

    private func run(serial: Int, force: Bool) async {
        guard auth.isSignedIn, let user = auth.currentUser,
              let origin = ServerOrigin.canonical(for: auth.server) else {
            loadedRevision = ""
            publish(WatchSnapshot.signedOut)
            return
        }
        let revision = "\(origin)|\(user.id)"
        if !force && loadedRevision == revision {
            publish(snapshot)
            return
        }
        do {
            let records = try await api.fetchAgents()
            guard serial == generation, !Task.isCancelled else { return }
            agentsRevision += 1
            loadedRevision = revision
            let next = WatchSnapshot(
                revision: revision, agentsRevision: agentsRevision,
                signedIn: true, userID: user.id,
                agents: records.map(\.agent), syncError: nil
            )
            publish(next)
            await syncIcons(records, revision: revision, serial: serial)
        } catch is CancellationError {
            return
        } catch {
            guard serial == generation else { return }
            AicLog.debug("watch agent sync failed: \(error.localizedDescription)")
            var next = snapshot
            if next.revision != revision {
                next = WatchSnapshot(
                    revision: revision, agentsRevision: agentsRevision,
                    signedIn: true, userID: user.id, agents: [], syncError: nil
                )
            }
            next.signedIn = auth.isSignedIn
            next.syncError = error.localizedDescription
            publish(next)
        }
    }

    private func syncIcons(_ records: [WatchAgentRecord], revision: String, serial: Int) async {
        for record in records where !record.iconPath.isEmpty {
            if Task.isCancelled || serial != generation { return }
            do {
                let data = try await api.downloadIcon(path: record.iconPath)
                guard serial == generation else { return }
                let file = try makeThumbnail(data: data, agentID: record.agent.id)
                onIcon(file, [
                    "type": WatchMessage.agentIcon,
                    "revision": revision,
                    "agent_id": record.agent.id,
                    "icon_version": record.agent.iconVersion,
                ])
            } catch is CancellationError {
                return
            } catch {
                AicLog.debug("watch icon sync failed for \(record.agent.id): \(error.localizedDescription)")
            }
        }
    }

    private func makeThumbnail(data: Data, agentID: String) throws -> URL {
        guard let image = UIImage(data: data) else { throw WatchPhoneError.badResponse }
        let bounds = CGRect(x: 0, y: 0, width: 256, height: 256)
        let renderer = UIGraphicsImageRenderer(size: bounds.size)
        let output = renderer.pngData { _ in image.draw(in: bounds) }
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent("watch-agent-icons", isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        let filename = Data(agentID.utf8).base64EncodedString()
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "+", with: "-")
        let url = directory.appendingPathComponent(filename + ".png")
        try output.write(to: url, options: .atomic)
        return url
    }

    private func publish(_ next: WatchSnapshot) {
        snapshot = next
        onSnapshot(next)
    }
}
