//
//  WorkspaceView.swift
//  aic-pod · mobile/ios
//
//  工作区：平台会话页面由 WKWebView 承载，原生不覆盖底部导航。
//  加载中与加载失败都留原生出口（设置 / 退出登录）：
//  服务器不可达时网页加载不出来，网页里的设置入口也就不存在。
//

import SwiftUI

struct WorkspaceView: View {
    @ObservedObject var model: WorkspaceViewModel
    @ObservedObject var config: ServerConfig
    /// 打开原生设置（改服务器地址）。
    var onOpenSettings: () -> Void = {}
    /// 回到原生登录页。
    var onSignOut: () -> Void = {}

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
                reloadToken: model.reloadToken,
                onStart: {
                    Task { @MainActor in model.loadStarted() }
                },
                onLoad: {
                    Task { @MainActor in model.loadFinished() }
                },
                onFail: { message in
                    Task { @MainActor in model.loadFailed(message) }
                }
            )
            if model.isLoading {
                loadingOverlay
                    .transition(.opacity)
            }
            if let error = model.loadError {
                failurePanel(error)
                    .transition(.opacity)
            }
        }
        // 遮罩出现 / 消失走透明度过渡：登录页 → 加载中 → 网页首帧不再硬切。
        .animation(.easeInOut(duration: 0.2), value: model.isLoading)
        .animation(.easeInOut(duration: 0.2), value: model.loadError)
    }

    /// 加载中：遮罩上留设置入口，不让用户在没有网页菜单时无路可走。
    private var loadingOverlay: some View {
        VStack(spacing: 12) {
            ProgressView()
                .controlSize(.large)
            Text(config.t("workspace.loading"))
                .font(.system(size: 14))
                .foregroundStyle(Color.brandSecondary)
            secondaryButton(config.t("workspace.settings"), action: onOpenSettings)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        // 全不透明：加载期间完全盖住 WebView，不露出其未渲染的空窗。
        .background(Color.brandBackground)
    }

    /// 加载失败：重试为主操作，设置与退出登录为出口。
    private func failurePanel(_ error: String) -> some View {
        VStack(spacing: 8) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 26))
                .foregroundStyle(Color.brandSecondary)
            Text(config.t("workspace.load_failed"))
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(Color.brandPrimary)
            Text(error)
                .font(.system(size: 13))
                .foregroundStyle(Color.brandSecondary)
                .multilineTextAlignment(.center)
            Button {
                model.reload()
            } label: {
                Text(config.t("common.retry"))
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(Brand.onInk)
                    .frame(width: 180, height: 44)
                    .background(Brand.ink)
                    .clipShape(RoundedRectangle(cornerRadius: 10))
            }
            .padding(.top, 8)
            secondaryButton(config.t("workspace.settings"), action: onOpenSettings)
            secondaryButton(config.t("settings.sign_out"), action: onSignOut)
        }
        .padding(20)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Color.brandBackground)
    }

    private func secondaryButton(_ title: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 14))
                .foregroundStyle(Color.brandSecondary)
                .frame(height: 36)
        }
    }
}
