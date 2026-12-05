import Foundation

@main
enum WatchRealtimeStoreTests {
    private static var count = 0

    private static func expect(_ condition: @autoclosure () -> Bool, _ message: String) {
        count += 1
        precondition(condition(), message)
    }

    static func main() throws {
        let suite = "WatchRealtimeStoreTests.\(UUID().uuidString)"
        guard let defaults = UserDefaults(suiteName: suite) else { preconditionFailure("missing suite") }
        defaults.removePersistentDomain(forName: suite)
        defer { defaults.removePersistentDomain(forName: suite) }
        let store = WatchRealtimeStore(defaults: defaults)
        let originA = "https://a.example.com"
        let originB = "https://b.example.com"

        try store.save(origin: originA, uid: "uid-a", agentID: "agent-a", sessionID: "session-a")
        expect(store.sessionID(origin: originA, uid: "uid-a", agentID: "agent-a") == "session-a",
               "saved session should load")
        expect(store.sessionID(origin: originA, uid: "uid-a", agentID: "agent-b") == nil,
               "agent IDs must be isolated")
        expect(store.sessionID(origin: originA, uid: "uid-b", agentID: "agent-a") == nil,
               "accounts must be isolated")
        expect(store.sessionID(origin: originB, uid: "uid-a", agentID: "agent-a") == nil,
               "origins must be isolated")

        try store.save(origin: originA, uid: "uid-b", agentID: "agent-a", sessionID: "session-b")
        store.clearAccount(origin: originA, uid: "uid-a")
        expect(store.sessionID(origin: originA, uid: "uid-a", agentID: "agent-a") == nil,
               "account cleanup should remove its sessions")
        expect(store.sessionID(origin: originA, uid: "uid-b", agentID: "agent-a") == "session-b",
               "account cleanup must not remove other accounts")
        print("WatchRealtimeStoreTests: \(count) passed")
    }
}
