//
//  WorkspaceView.swift
//  aic-pod · mobile/ios
//
//  工作区：平台会话页面由 WKWebView 承载，原生不覆盖底部导航。
//  客户端设置由平台用户菜单经 aicHost.settings_open 打开。
//

import SwiftUI

struct WorkspaceView: View {
    @ObservedObject var model: WorkspaceViewModel
    @ObservedObject var config: ServerConfig

    var body: some View {
        content
            .background(Color.brandBackground)
    }

    private var content: some View {
        ZStack {
            WebViewContainer(
                url: model.workspaceURL,
                auth: model.auth,
                bridge: model.bridge,
                onLoad: {
                    Task { @MainActor in model.loadFinished() }
                },
                onFail: { message in
                    Task { @MainActor in model.loadFailed(message) }
                },
                onPageError: { message in
                    Task { @MainActor in model.pageError(message) }
                }
            )
            if model.isLoading {
                ProgressView()
                    .controlSize(.large)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(Color.brandBackground.opacity(0.85))
            }
            if let error = model.loadError {
                VStack(spacing: 8) {
                    Image(systemName: "exclamationmark.triangle")
                        .font(.system(size: 26))
                        .foregroundStyle(.secondary)
                    Text(error)
                        .font(.system(size: 13))
                        .foregroundStyle(.secondary)
                        .multilineTextAlignment(.center)
                    Button {
                        model.reload()
                    } label: {
                        Text(config.t("common.retry"))
                            .font(.system(size: 14, weight: .medium))
                    }
                }
                .padding(20)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(Color.brandBackground)
            }
        }
    }
}
