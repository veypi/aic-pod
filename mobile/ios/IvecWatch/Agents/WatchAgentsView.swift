import SwiftUI
import UIKit

struct WatchAgentsView: View {
    @ObservedObject var model: WatchAppModel
    @State private var selection = ""

    var body: some View {
        Group {
            if !model.snapshot.signedIn {
                WatchEmptyView(
                    systemImage: "iphone",
                    text: WatchL10n.text("watch.login_required")
                )
            } else if model.snapshot.agents.isEmpty {
                VStack(spacing: 12) {
                    WatchEmptyView(
                        systemImage: "person.crop.circle",
                        text: WatchL10n.text("watch.no_agents")
                    )
                    if let error = model.snapshot.syncError ?? model.errorMessage {
                        Text(error).font(.footnote).foregroundStyle(.red).multilineTextAlignment(.center)
                    }
                }
            } else {
                TabView(selection: $selection) {
                    ForEach(model.snapshot.agents) { agent in
                        Button { model.open(agent) } label: {
                            VStack(spacing: 10) {
                                avatar(agent)
                                Text(agent.name)
                                    .font(.headline)
                                    .lineLimit(2)
                                    .minimumScaleFactor(0.8)
                                Text(WatchL10n.text("watch.tap_to_talk"))
                                    .font(.caption2)
                                    .foregroundStyle(.secondary)
                            }
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .tag(agent.id)
                    }
                }
                .tabViewStyle(.page)
                .refreshable { model.refresh() }
            }
        }
        .onAppear {
            if selection.isEmpty { selection = model.snapshot.agents.first?.id ?? "" }
            model.refresh()
        }
        .onChange(of: model.snapshot.agentsRevision) { _, _ in
            if !model.snapshot.agents.contains(where: { $0.id == selection }) {
                selection = model.snapshot.agents.first?.id ?? ""
            }
        }
    }

    @ViewBuilder
    private func avatar(_ agent: WatchAgent) -> some View {
        let _ = model.iconRevision
        if let image = UIImage(contentsOfFile: model.iconURL(for: agent).path) {
            Image(uiImage: image)
                .resizable()
                .scaledToFill()
                .frame(width: 96, height: 96)
                .clipShape(RoundedRectangle(cornerRadius: 24, style: .continuous))
        } else {
            ZStack {
                RoundedRectangle(cornerRadius: 24, style: .continuous)
                    .fill(.blue.gradient)
                    .frame(width: 96, height: 96)
                Text(String(agent.name.prefix(1)))
                    .font(.largeTitle)
                    .bold()
            }
        }
    }
}

private struct WatchEmptyView: View {
    let systemImage: String
    let text: String

    var body: some View {
        VStack(spacing: 12) {
            Image(systemName: systemImage).font(.largeTitle).foregroundStyle(.secondary)
            Text(text).font(.footnote).multilineTextAlignment(.center)
        }
        .padding()
    }
}
