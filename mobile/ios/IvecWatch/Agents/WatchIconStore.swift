import CryptoKit
import Foundation
import WatchConnectivity

struct WatchIconStore {
    enum Outcome {
        /// 头像已落盘；uid 来自传输 metadata（origin|uid）。
        case installed(uid: String)
        /// metadata 不完整：不是头像文件，直接忽略。
        case ignored
        case failed(String)
    }

    private static var root: URL {
        FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("agent-icons", isDirectory: true)
    }

    static func url(uid: String, agentID: String) -> URL {
        root.appendingPathComponent(hash(uid), isDirectory: true)
            .appendingPathComponent(hash(agentID) + ".png")
    }

    /// 收头像必须在 WCSessionDelegate 回调里同步完成：回调一返回，系统就把 inbox 里的
    /// 文件删掉，异步再处理时文件已经不在了。uid 取自 metadata，落盘目录按账号隔离，
    /// 所以文件先到、快照后到也不会丢。
    static func receive(_ file: WCSessionFile) -> Outcome {
        let metadata = file.metadata ?? [:]
        guard metadata["type"] as? String == WatchMessage.agentIcon,
              let revision = metadata["revision"] as? String,
              let agentID = metadata["agent_id"] as? String,
              let uid = revision.split(separator: "|", maxSplits: 1).last.map(String.init),
              !uid.isEmpty else {
            return .ignored
        }
        do {
            try install(from: file.fileURL, uid: uid, agentID: agentID)
            return .installed(uid: uid)
        } catch {
            return .failed(error.localizedDescription)
        }
    }

    static func install(from temporary: URL, uid: String, agentID: String) throws {
        let destination = url(uid: uid, agentID: agentID)
        let manager = FileManager.default
        try manager.createDirectory(at: destination.deletingLastPathComponent(), withIntermediateDirectories: true)
        if manager.fileExists(atPath: destination.path) {
            try manager.removeItem(at: destination)
        }
        try manager.moveItem(at: temporary, to: destination)
    }

    static func clear(uid: String) {
        guard !uid.isEmpty else { return }
        try? FileManager.default.removeItem(at: root.appendingPathComponent(hash(uid), isDirectory: true))
    }

    private static func hash(_ value: String) -> String {
        SHA256.hash(data: Data(value.utf8)).map { String(format: "%02x", $0) }.joined()
    }
}
