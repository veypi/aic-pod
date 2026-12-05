import SwiftUI

@main
struct IvecWatchApp: App {
    @StateObject private var model = WatchAppModel()
    @Environment(\.scenePhase) private var scenePhase

    var body: some Scene {
        WindowGroup {
            Group {
                if let agent = model.activeAgent {
                    WatchRealtimeView(agent: agent, model: model, realtime: model.realtime)
                } else {
                    WatchAgentsView(model: model)
                }
            }
            .onAppear { model.start() }
            .onChange(of: scenePhase) { _, phase in
                if phase != .active { model.closeConversation() }
            }
        }
    }
}
