//
//  WatchRealtimeStore.swift
//  aic-pod · mobile/ios
//
//  只保存非敏感 sessionID；token 永远不进这里。
//

import Foundation

struct WatchRealtimeRecord: Codable, Equatable {
    var agentID: String
    var sessionID: String
}

final class WatchRealtimeStore {
    private let defaults: UserDefaults
    private let prefix = "watch.realtime.v1."

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
    }

    func sessionID(origin: String, uid: String, agentID: String) -> String? {
        guard let data = defaults.data(forKey: key(origin: origin, uid: uid, agentID: agentID)),
              let record = try? JSONDecoder().decode(WatchRealtimeRecord.self, from: data),
              record.agentID == agentID, !record.sessionID.isEmpty else {
            return nil
        }
        return record.sessionID
    }

    func save(origin: String, uid: String, agentID: String, sessionID: String) throws {
        let record = WatchRealtimeRecord(agentID: agentID, sessionID: sessionID)
        let data = try JSONEncoder().encode(record)
        defaults.set(data, forKey: key(origin: origin, uid: uid, agentID: agentID))
    }

    func remove(origin: String, uid: String, agentID: String) {
        defaults.removeObject(forKey: key(origin: origin, uid: uid, agentID: agentID))
    }

    func clearAccount(origin: String, uid: String) {
        let accountPrefix = "\(prefix)\(origin)|\(uid)|"
        for key in defaults.dictionaryRepresentation().keys where key.hasPrefix(accountPrefix) {
            defaults.removeObject(forKey: key)
        }
    }

    private func key(origin: String, uid: String, agentID: String) -> String {
        "\(prefix)\(origin)|\(uid)|\(agentID)"
    }
}
