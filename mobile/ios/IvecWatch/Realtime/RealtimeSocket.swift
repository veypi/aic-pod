import Foundation

actor RealtimeSocket {
    private var session: URLSession?
    private var task: URLSessionWebSocketTask?

    func connect(url: URL, token: String) {
        close()
        let configuration = URLSessionConfiguration.ephemeral
        configuration.httpCookieStorage = nil
        configuration.httpShouldSetCookies = false
        let session = URLSession(configuration: configuration)
        var request = URLRequest(url: url)
        request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        let task = session.webSocketTask(with: request)
        self.session = session
        self.task = task
        task.resume()
    }

    func send(_ event: [String: Any]) async throws {
        guard let task else { throw RealtimeSocketError.closed }
        let data = try JSONSerialization.data(withJSONObject: event)
        guard let text = String(data: data, encoding: .utf8) else { throw RealtimeSocketError.closed }
        try await task.send(.string(text))
    }

    func receive() async throws -> [String: Any] {
        guard let task else { throw RealtimeSocketError.closed }
        let message = try await task.receive()
        let data: Data
        switch message {
        case let .string(text):
            data = Data(text.utf8)
        case let .data(value):
            data = value
        @unknown default:
            throw RealtimeSocketError.invalidEvent
        }
        guard let event = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw RealtimeSocketError.invalidEvent
        }
        return event
    }

    func close() {
        task?.cancel(with: .normalClosure, reason: nil)
        session?.invalidateAndCancel()
        task = nil
        session = nil
    }
}

enum RealtimeSocketError: LocalizedError {
    case closed
    case invalidEvent

    var errorDescription: String? {
        switch self {
        case .closed: return WatchL10n.text("watch.disconnected")
        case .invalidEvent: return WatchL10n.text("watch.invalid_event")
        }
    }
}
