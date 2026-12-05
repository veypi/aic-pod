import AVFAudio
import Foundation

final class WatchAudioCapture {
    var onFrame: ((Data) -> Void)?
    var onError: ((Error) -> Void)?

    private let engine = AVAudioEngine()
    private var converter: AVAudioConverter?
    private var tapping = false
    private var sessionActive = false
    private var pending = Data()
    private let frameSize = 320 * 2
    private let targetFormat = AVAudioFormat(
        commonFormat: .pcmFormatFloat32, sampleRate: 16000, channels: 1, interleaved: false
    )!

    func start() async throws {
        let granted = await withCheckedContinuation { continuation in
            AVAudioApplication.requestRecordPermission { granted in
                continuation.resume(returning: granted)
            }
        }
        guard granted else { throw WatchAudioError.microphoneDenied }
        let audioSession = AVAudioSession.sharedInstance()
        try audioSession.setCategory(.playAndRecord, mode: .spokenAudio)
        try audioSession.setActive(true)
        sessionActive = true

        let input = engine.inputNode
        let inputFormat = input.outputFormat(forBus: 0)
        guard inputFormat.sampleRate > 0, inputFormat.channelCount > 0,
              let converter = AVAudioConverter(from: inputFormat, to: targetFormat) else {
            throw WatchAudioError.invalidFormat
        }
        self.converter = converter
        pending.removeAll(keepingCapacity: true)
        input.installTap(onBus: 0, bufferSize: 1024, format: inputFormat) { [weak self] buffer, _ in
            self?.convert(buffer)
        }
        tapping = true
        engine.prepare()
        do {
            try engine.start()
        } catch {
            stop()
            throw error
        }
    }

    func stop() {
        if tapping { engine.inputNode.removeTap(onBus: 0) }
        tapping = false
        engine.stop()
        converter = nil
        if pending.count >= 2 {
            let count = pending.count - pending.count % 2
            onFrame?(Data(pending.prefix(count)))
        }
        pending.removeAll(keepingCapacity: false)
        if sessionActive {
            do {
                try AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            } catch {
                onError?(error)
            }
        }
        sessionActive = false
    }

    private func convert(_ input: AVAudioPCMBuffer) {
        guard let converter else { return }
        let ratio = targetFormat.sampleRate / input.format.sampleRate
        let capacity = AVAudioFrameCount(Double(input.frameLength) * ratio) + 32
        guard let output = AVAudioPCMBuffer(pcmFormat: targetFormat, frameCapacity: capacity) else { return }
        var consumed = false
        var conversionError: NSError?
        converter.convert(to: output, error: &conversionError) { _, status in
            if consumed {
                status.pointee = .noDataNow
                return nil
            }
            consumed = true
            status.pointee = .haveData
            return input
        }
        if let conversionError {
            onError?(conversionError)
            return
        }
        guard output.frameLength > 0, let samples = output.floatChannelData?[0] else { return }
        var pcm = Data(capacity: Int(output.frameLength) * 2)
        for index in 0..<Int(output.frameLength) {
            let value = max(-1, min(1, samples[index]))
            let sample = Int16((value * Float(Int16.max)).rounded())
            withUnsafeBytes(of: sample.littleEndian) { pcm.append(contentsOf: $0) }
        }
        pending.append(pcm)
        while pending.count >= frameSize {
            onFrame?(Data(pending.prefix(frameSize)))
            pending.removeFirst(frameSize)
        }
    }
}

enum WatchAudioError: LocalizedError {
    case microphoneDenied
    case invalidFormat
    case playbackFailed
    case unsupportedDriver

    var errorDescription: String? {
        switch self {
        case .microphoneDenied: return WatchL10n.text("watch.microphone_denied")
        case .invalidFormat: return WatchL10n.text("watch.audio_failed")
        case .playbackFailed: return WatchL10n.text("watch.audio_failed")
        case .unsupportedDriver: return WatchL10n.text("watch.unsupported_driver")
        }
    }
}
