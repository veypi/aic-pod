import Foundation

@main
enum WatchContractTests {
    private static var count = 0

    private static func expect(_ condition: @autoclosure () -> Bool, _ message: String) {
        count += 1
        precondition(condition(), message)
    }

    static func main() throws {
        let agent = WatchAgent(id: "aic", name: "Kimi", model: "model-a", iconVersion: "v1")
        let snapshot = WatchSnapshot(
            revision: "https://example.com|uid", agentsRevision: 3,
            signedIn: true, userID: "uid", agents: [agent], syncError: nil
        )
        let context = try WatchMessage.encode(WatchMessage.snapshot, snapshot)
        let decoded = try WatchMessage.decode(WatchMessage.snapshot, WatchSnapshot.self, from: context)
        expect(decoded == snapshot, "snapshot should round-trip")
        let raw = String(data: try JSONSerialization.data(withJSONObject: context), encoding: .utf8) ?? ""
        expect(!raw.contains("accessToken") && !raw.contains("refreshToken"),
               "persistent applicationContext must not contain credentials")
        expect(!raw.contains("access_token") && !raw.contains("refresh_token"),
               "wire credential names must not enter applicationContext either")

        let start = WatchRealtimeStart(
            revision: snapshot.revision, agentID: agent.id, sessionID: "session-1",
            server: "https://example.com", accessToken: "secret",
            accessTokenExpiresAt: 100, driver: "chat", sampleRate: 16000
        )
        let reply = WatchReply.success(start)
        let replyMessage = try WatchMessage.encode(WatchMessage.realtimeStartReply, reply)
        let decodedReply = try WatchMessage.decode(
            WatchMessage.realtimeStartReply, WatchReply.self, from: replyMessage
        )
        expect(decodedReply == reply, "direct realtime reply should round-trip")
        expect(decodedReply.start?.accessToken == "secret", "access token is limited to the direct reply")

        let token = WatchTokenRefresh(
            revision: snapshot.revision, accessToken: "secret-2", accessTokenExpiresAt: 200
        )
        let tokenMessage = try WatchMessage.encode(
            WatchMessage.realtimeTokenReply, WatchReply.refreshed(token)
        )
        let decodedToken = try WatchMessage.decode(
            WatchMessage.realtimeTokenReply, WatchReply.self, from: tokenMessage
        )
        expect(decodedToken == WatchReply.refreshed(token), "token reply should round-trip")
        expect(decodedToken.token?.accessToken == "secret-2",
               "refreshed token is limited to the direct reply")
        expect(WatchMessage.replyType(for: WatchMessage.realtimeToken) == WatchMessage.realtimeTokenReply,
               "token request must map to its own reply type")
        expect(WatchMessage.replyType(for: WatchMessage.realtimeStart) == WatchMessage.realtimeStartReply,
               "start request must map to its own reply type")

        do {
            _ = try WatchMessage.decode(WatchMessage.snapshot, WatchSnapshot.self, from: replyMessage)
            preconditionFailure("mismatched message type must fail")
        } catch {
            count += 1
        }
        print("WatchContractTests: \(count) passed")
    }
}
