import SwiftUI

struct WatchRealtimeView: View {
    let agent: WatchAgent
    @ObservedObject var model: WatchAppModel
    /// 状态与文字都在这个 controller 上：必须单独观察，嵌套在 model 里不会触发刷新。
    @ObservedObject var realtime: WatchRealtimeController

    var body: some View {
        VStack(spacing: 8) {
            HStack {
                Button(WatchL10n.text("watch.back")) { model.closeConversation() }
                    .font(.caption)
                Spacer()
                Text(agent.name).font(.caption).lineLimit(1)
            }

            Spacer(minLength: 0)
            Text(statusText)
                .font(.headline)
                .foregroundStyle(realtime.state == .failed ? .red : .primary)

            if realtime.state == .connecting {
                ProgressView()
            } else {
                Text(realtime.transcript.isEmpty ? " " : realtime.transcript)
                    .font(.footnote)
                    .lineLimit(3)
                    .minimumScaleFactor(0.85)
                    .frame(minHeight: 42)
            }

            if let error = realtime.errorMessage {
                Text(error).font(.caption2).foregroundStyle(.red).lineLimit(2)
            }

            Button { realtime.primaryAction() } label: {
                Label(actionText, systemImage: actionIcon)
                    .frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
            .tint(buttonColor)
            .disabled(realtime.state == .idle || realtime.state == .connecting)
        }
        .padding(.horizontal, 8)
        .padding(.bottom, 4)
    }

    private var statusText: String {
        switch realtime.state {
        case .idle, .connecting: return WatchL10n.text("watch.connecting")
        case .ready: return WatchL10n.text("watch.ready")
        case .recording: return WatchL10n.text("watch.listening")
        case .thinking: return WatchL10n.text("watch.thinking")
        case .speaking: return WatchL10n.text("watch.speaking")
        case .failed: return WatchL10n.text("watch.failed")
        }
    }

    private var actionText: String {
        switch realtime.state {
        case .ready: return WatchL10n.text("watch.speak")
        case .recording: return WatchL10n.text("watch.finish")
        case .thinking, .speaking: return WatchL10n.text("watch.interrupt")
        case .failed: return WatchL10n.text("watch.retry")
        case .idle, .connecting: return WatchL10n.text("watch.connecting")
        }
    }

    private var actionIcon: String {
        switch realtime.state {
        case .ready: return "mic.fill"
        case .recording: return "stop.fill"
        case .thinking, .speaking: return "hand.raised.fill"
        case .failed: return "arrow.clockwise"
        case .idle, .connecting: return "ellipsis"
        }
    }

    private var buttonColor: Color {
        switch realtime.state {
        case .recording: return .red
        case .thinking, .speaking: return .orange
        default: return .blue
        }
    }
}
