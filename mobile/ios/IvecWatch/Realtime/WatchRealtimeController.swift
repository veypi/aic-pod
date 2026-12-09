import Foundation

@MainActor
final class WatchRealtimeController: ObservableObject {
    enum State: Equatable {
        case idle
        case connecting
        case ready
        case recording
        case thinking
        case speaking
        case failed
    }

    /// 服务端 audio.append 缓冲上限 4MB（16kHz/16bit ≈ 131 秒），超限整段丢弃，所以到点自动提交。
    private static let maxRecordingSeconds: Double = 110

    @Published private(set) var state = State.idle
    @Published var transcript = ""
    @Published var errorMessage: String?

    var startProvider: (() async throws -> WatchRealtimeStart)?
    var tokenProvider: (() async throws -> WatchTokenRefresh)?

    private let socket = RealtimeSocket()
    private let capture = WatchAudioCapture()
    private let player = WatchSpeechPlayer()
    private var currentStart: WatchRealtimeStart?
    private var receiveTask: Task<Void, Never>?
    private var audioContinuation: AsyncStream<Data>.Continuation?
    private var audioSendTask: Task<Void, Error>?
    private var recordLimitTask: Task<Void, Never>?
    private var connectionSerial = 0
    private var wantsConnection = false
    private var captureActive = false
    private var responseActive = false
    private var activeTurnID = ""
    /// 被打断的轮次：迟到的 assistant.audio / started 一律丢弃（服务端 TTS 是异步队列，
    /// 打断后仍有分段在飞）。每次连接开始时清空。
    private var interruptedTurns: Set<String> = []
    private var assistantText = ""
    private var reconnectAttempts = 0
    private var accessToken = ""
    private var tokenExpiresAt: TimeInterval = 0
    private var tokenTask: Task<String, Error>?

    init() {
        player.onSpeakingChange = { [weak self] speaking in
            guard let self, self.wantsConnection else { return }
            if speaking {
                self.state = .speaking
            } else if self.state == .speaking || self.state == .thinking {
                self.state = self.responseActive ? .thinking : .ready
            }
        }
        player.onError = { [weak self] error in self?.errorMessage = error.localizedDescription }
        player.tokenProvider = { [weak self] in
            guard let self else { throw RealtimeSocketError.closed }
            return try await self.currentToken()
        }
        capture.onError = { [weak self] error in
            Task { @MainActor [weak self] in self?.errorMessage = error.localizedDescription }
        }
    }

    func connect(manual: Bool = true) async {
        guard startProvider != nil else { return }
        wantsConnection = true
        if manual { reconnectAttempts = 0 }
        errorMessage = nil
        state = .connecting
        connectionSerial += 1
        let serial = connectionSerial
        receiveTask?.cancel()
        abortCapture()
        player.stop()
        await socket.close()
        do {
            guard let start = try await startProvider?() else { return }
            guard serial == connectionSerial, wantsConnection else { return }
            guard start.driver == "chat" else { throw WatchAudioError.unsupportedDriver }
            let url = try Self.webSocketURL(start)
            currentStart = start
            accessToken = start.accessToken
            tokenExpiresAt = start.accessTokenExpiresAt
            tokenTask = nil
            interruptedTurns.removeAll()
            await socket.connect(url: url, token: start.accessToken)
            receiveTask = Task { [weak self] in
                await self?.receiveLoop(serial: serial)
            }
        } catch {
            guard serial == connectionSerial else { return }
            state = .failed
            errorMessage = error.localizedDescription
        }
    }

    func close() async {
        wantsConnection = false
        connectionSerial += 1
        receiveTask?.cancel()
        receiveTask = nil
        abortCapture()
        player.stop()
        await socket.close()
        currentStart = nil
        accessToken = ""
        tokenExpiresAt = 0
        tokenTask = nil
        interruptedTurns.removeAll()
        responseActive = false
        activeTurnID = ""
        assistantText = ""
        transcript = ""
        state = .idle
    }

    func primaryAction() {
        switch state {
        case .ready:
            Task { await startRecording() }
        case .recording:
            Task { await stopRecording(commit: true) }
        case .thinking, .speaking:
            Task { await interrupt() }
        case .failed:
            Task { await connect() }
        case .idle, .connecting:
            break
        }
    }

    private func receiveLoop(serial: Int) async {
        while serial == connectionSerial && wantsConnection && !Task.isCancelled {
            do {
                let event = try await socket.receive()
                handle(event, serial: serial)
            } catch {
                guard serial == connectionSerial, wantsConnection, !Task.isCancelled else { return }
                await handleDisconnect(serial: serial)
                return
            }
        }
    }

    private func handleDisconnect(serial: Int) async {
        abortCapture()
        player.stop()
        guard reconnectAttempts < 1 else {
            state = .failed
            errorMessage = WatchL10n.text("watch.disconnected")
            return
        }
        reconnectAttempts += 1
        await connect(manual: false)
    }

    private func handle(_ event: [String: Any], serial: Int) {
        guard serial == connectionSerial else { return }
        switch event["type"] as? String ?? "" {
        case "session.ready":
            guard event["driver"] as? String == "chat" else {
                state = .failed
                errorMessage = WatchL10n.text("watch.unsupported_driver")
                return
            }
            reconnectAttempts = 0
            responseActive = false
            state = .ready
        case "assistant.started":
            let turnID = event["turn_id"] as? String ?? ""
            guard !interruptedTurns.contains(turnID) else { return }
            responseActive = true
            activeTurnID = turnID
            assistantText = ""
            transcript = ""
            state = .thinking
        case "assistant.audio":
            let turnID = event["turn_id"] as? String ?? activeTurnID
            // 录音中不开始播报：播报会把音频会话切到 .playback，输入会被打断。
            guard state != .recording, !interruptedTurns.contains(turnID) else { return }
            guard let start = currentStart,
                  let path = event["url"] as? String,
                  let server = URL(string: start.server) else { return }
            player.enqueue(WatchSpeechPlayer.Item(
                turnID: turnID,
                sequence: event["audio_seq"] as? Int ?? event["seq"] as? Int ?? 0,
                path: path, server: server
            ))
        case "MESSAGE_DELTA":
            // chat 驱动没有 assistant.transcript.delta：助手文本走转发的会话事件。
            guard event["kind"] as? String == "text" else { return }
            assistantText += event["delta"] as? String ?? ""
            transcript = assistantText
        case "assistant.done":
            if let turnID = event["turn_id"] as? String, !activeTurnID.isEmpty, turnID != activeTurnID {
                return
            }
            responseActive = false
            activeTurnID = ""
            if event["status"] as? String == "failed" {
                errorMessage = event["error"] as? String ?? WatchL10n.text("watch.assistant_failed")
            }
            if !player.isActive { state = .ready }
        case "turn.interrupted":
            let turnID = event["turn_id"] as? String ?? activeTurnID
            if !turnID.isEmpty { interruptedTurns.insert(turnID) }
            responseActive = false
            activeTurnID = ""
            player.stop()
            state = .ready
        case "user.speech.stopped":
            if state == .recording { state = .thinking }
        case "user.transcript.final":
            transcript = event["delta"] as? String ?? ""
            state = .thinking
        case "error":
            errorMessage = Self.errorText(event["error"])
            if event["scope"] as? String == "stt" { state = .ready }
        default:
            break
        }
    }

    /// 音频分段下载用的令牌：快过期就回 iPhone 换新，并发下载共用同一次续期。
    private func currentToken() async throws -> String {
        if Date().timeIntervalSince1970 + 60 < tokenExpiresAt { return accessToken }
        if let task = tokenTask { return try await task.value }
        guard let tokenProvider else { throw RealtimeSocketError.closed }
        let task = Task<String, Error> { [weak self] in
            guard let self else { throw RealtimeSocketError.closed }
            let refreshed = try await tokenProvider()
            guard refreshed.revision == self.currentStart?.revision else {
                throw WatchBridgeError.staleRevision
            }
            self.accessToken = refreshed.accessToken
            self.tokenExpiresAt = refreshed.accessTokenExpiresAt
            return refreshed.accessToken
        }
        tokenTask = task
        defer { tokenTask = nil }
        return try await task.value
    }

    private func startRecording() async {
        guard state == .ready, let start = currentStart else { return }
        player.stop()
        responseActive = false
        errorMessage = nil
        let serial = connectionSerial
        let (stream, continuation) = AsyncStream<Data>.makeStream()
        audioContinuation = continuation
        capture.onFrame = { frame in continuation.yield(frame) }
        audioSendTask = Task { [weak self] in
            guard let self else { return }
            for await frame in stream {
                guard serial == self.connectionSerial else { return }
                try await self.socket.send([
                    "type": "audio.append",
                    "sample_rate": start.sampleRate,
                    "audio": frame.base64EncodedString(),
                ])
            }
        }
        do {
            try await capture.start()
            captureActive = true
            state = .recording
            try await socket.send(["type": "user.speech.started"])
            recordLimitTask = Task { [weak self] in
                try? await Task.sleep(nanoseconds: UInt64(Self.maxRecordingSeconds * 1_000_000_000))
                guard let self, !Task.isCancelled, self.captureActive else { return }
                await self.stopRecording(commit: true)
            }
        } catch {
            abortCapture()
            state = .ready
            errorMessage = error.localizedDescription
        }
    }

    private func stopRecording(commit: Bool) async {
        guard captureActive, let start = currentStart else { return }
        recordLimitTask?.cancel()
        recordLimitTask = nil
        capture.stop()
        captureActive = false
        capture.onFrame = nil
        audioContinuation?.finish()
        audioContinuation = nil
        do {
            try await audioSendTask?.value
            audioSendTask = nil
            if commit {
                try await socket.send([
                    "type": "audio.commit", "input_id": UUID().uuidString,
                    "session_id": start.sessionID,
                ])
                state = .thinking
            } else {
                state = .ready
            }
        } catch {
            audioSendTask = nil
            state = .ready
            errorMessage = error.localizedDescription
        }
    }

    private func abortCapture() {
        recordLimitTask?.cancel()
        recordLimitTask = nil
        capture.stop()
        captureActive = false
        capture.onFrame = nil
        audioContinuation?.finish()
        audioContinuation = nil
        audioSendTask?.cancel()
        audioSendTask = nil
    }

    private func interrupt() async {
        if captureActive { await stopRecording(commit: false) }
        player.stop()
        responseActive = false
        if !activeTurnID.isEmpty { interruptedTurns.insert(activeTurnID) }
        activeTurnID = ""
        do {
            try await socket.send(["type": "interrupt"])
            state = .ready
        } catch {
            state = .failed
            errorMessage = error.localizedDescription
        }
    }

    private static func webSocketURL(_ start: WatchRealtimeStart) throws -> URL {
        guard let server = URL(string: start.server),
              var components = URLComponents(url: server, resolvingAgainstBaseURL: false),
              let scheme = server.scheme else { throw RealtimeSocketError.closed }
        components.scheme = scheme == "https" ? "wss" : "ws"
        components.path = "/api/ai/sessions/\(start.sessionID)/realtime"
        components.query = nil
        guard let url = components.url else { throw RealtimeSocketError.closed }
        return url
    }

    private static func errorText(_ raw: Any?) -> String {
        if let text = raw as? String, !text.isEmpty { return text }
        if let object = raw as? [String: Any], let text = object["message"] as? String { return text }
        return WatchL10n.text("watch.assistant_failed")
    }
}
