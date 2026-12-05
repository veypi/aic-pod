import AVFAudio
import Foundation

@MainActor
final class WatchSpeechPlayer: NSObject {
    struct Item {
        var turnID: String
        var sequence: Int
        var path: String
        var server: URL
    }

    var onSpeakingChange: ((Bool) -> Void)?
    var onError: ((Error) -> Void)?
    /// 下载音频分段用的令牌：access token 会过期，由调用方按需续期。
    var tokenProvider: (() async throws -> String)?

    private var queue: [Item] = []
    private var player: AVAudioPlayer?
    private var downloading = false
    private var generation = 0

    var isActive: Bool { player != nil || downloading || !queue.isEmpty }

    func enqueue(_ item: Item) {
        queue.append(item)
        if let last = queue.lastIndex(where: { $0.turnID != item.turnID }) {
            let start = last + 1
            let ordered = queue[start...].sorted { $0.sequence < $1.sequence }
            queue.replaceSubrange(start..., with: ordered)
        } else {
            queue.sort { $0.sequence < $1.sequence }
        }
        pump()
    }

    func stop() {
        generation += 1
        queue.removeAll()
        player?.stop()
        player = nil
        downloading = false
        onSpeakingChange?(false)
        deactivate()
    }

    private func pump() {
        guard !downloading, player == nil, !queue.isEmpty else { return }
        let item = queue.removeFirst()
        downloading = true
        let serial = generation
        Task { [weak self] in
            guard let self else { return }
            do {
                let data = try await self.download(item)
                guard serial == self.generation else { return }
                self.downloading = false
                try self.play(data: data)
            } catch is CancellationError {
                return
            } catch {
                guard serial == self.generation else { return }
                self.downloading = false
                self.onError?(error)
                self.pump()
            }
        }
    }

    private func download(_ item: Item) async throws -> Data {
        guard let tokenProvider else { throw WatchAudioError.playbackFailed }
        let token = try await tokenProvider()
        let url = URL(string: item.path, relativeTo: item.server)?.absoluteURL ?? item.server
        var request = URLRequest(url: url)
        request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        let (data, response) = try await URLSession.shared.data(for: request)
        guard let http = response as? HTTPURLResponse, (200..<300).contains(http.statusCode) else {
            throw WatchAudioError.playbackFailed
        }
        return data
    }

    private func play(data: Data) throws {
        let session = AVAudioSession.sharedInstance()
        try session.setCategory(.playback)
        try session.setActive(true)
        let player = try AVAudioPlayer(data: data)
        player.delegate = self
        self.player = player
        guard player.play() else { throw WatchAudioError.playbackFailed }
        onSpeakingChange?(true)
    }

    private func finished() {
        player = nil
        onSpeakingChange?(false)
        if queue.isEmpty && !downloading {
            deactivate()
        } else {
            pump()
        }
    }

    private func deactivate() {
        do {
            try AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        } catch {
            onError?(error)
        }
    }
}

extension WatchSpeechPlayer: AVAudioPlayerDelegate {
    nonisolated func audioPlayerDidFinishPlaying(_ player: AVAudioPlayer, successfully flag: Bool) {
        Task { @MainActor [weak self] in
            if !flag { self?.onError?(WatchAudioError.playbackFailed) }
            self?.finished()
        }
    }
}
