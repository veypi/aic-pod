//
//  RootView.swift
//  aic-pod · mobile/ios
//
//  根视图：未登录显示原生登录页，登录后进工作区（WKWebView 全屏）。
//  登录态由原生认证管理器持有，网页只是它的镜像。
//

import SwiftUI
import UIKit

struct RootView: View {
    @ObservedObject var config: ServerConfig
    @ObservedObject var coordinator: AppCoordinator
    @ObservedObject private var auth: AuthManager
    @StateObject private var workspace: WorkspaceViewModel
    /// 一旦工作区打开过，后续前台恢复/刷新失败只叠提示层，不拆 WKWebView。
    @State private var workspaceOpened = false

    /// 冷启动首次恢复未成功前不放行工作区；已打开后保持原实例存活。
    private var mountsWorkspace: Bool {
        !showsLogin && (workspaceOpened || (auth.isReady && auth.recoveryError == nil))
    }

    init(config: ServerConfig, coordinator: AppCoordinator) {
        self.config = config
        self.coordinator = coordinator
        _auth = ObservedObject(wrappedValue: coordinator.auth)
        _workspace = StateObject(wrappedValue: WorkspaceViewModel(config: config, coordinator: coordinator))
    }

    /// 是否停在原生登录页：没有登录态，或网页要求回到原生登录。
    private var showsLogin: Bool {
        !auth.isSignedIn || coordinator.requiresNativeLogin
    }

    var body: some View {
        ZStack {
            if mountsWorkspace {
                ZStack {
                    WorkspaceView(
                        model: workspace,
                        config: config,
                        onOpenSettings: { coordinator.showsSettings = true },
                        onSignOut: { Task { await coordinator.signOutLocally() } }
                    )
                }
                .onAppear { workspaceOpened = true }
            } else if !showsLogin && !auth.isReady {
                Color.brandBackground
            }

            // 提示/错误层只做覆盖：若 mountsWorkspace 为真，下面的原 WebView 保持挂载。
            if !auth.isReady {
                VStack(spacing: 12) {
                    ProgressView()
                    Text(config.t("workspace.loading"))
                        .foregroundStyle(Color.brandSecondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(Color.brandBackground)
            } else if let error = auth.recoveryError {
                VStack(spacing: 12) {
                    Image(systemName: "exclamationmark.triangle")
                        .font(.system(size: 26))
                        .foregroundStyle(Color.brandSecondary)
                    Text(config.t("workspace.load_failed"))
                        .font(.system(size: 17, weight: .semibold))
                        .foregroundStyle(Color.brandPrimary)
                    Text(config.errorText(error))
                        .font(.system(size: 13))
                        .foregroundStyle(Color.brandSecondary)
                        .multilineTextAlignment(.center)
                    Button(config.t("common.retry")) { auth.resume() }
                        .buttonStyle(.borderedProminent)
                    Button(config.t("workspace.settings")) { coordinator.showsSettings = true }
                }
                .padding(24)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(Color.brandBackground)
            } else if !mountsWorkspace {
                LoginView(
                    config: config,
                    auth: auth,
                    onOpenSettings: { coordinator.showsSettings = true }
                )
            }

            // 网页里的 JS 报错：顶部可关闭的错误条，不打断工作区。
            if let message = coordinator.pageError {
                HStack(spacing: 12) {
                    Text(message)
                        .font(.system(size: 12))
                        .foregroundStyle(Color.brandPrimary)
                        .lineLimit(3)
                    Button(config.t("common.close")) {
                        coordinator.pageError = nil
                    }
                    .font(.system(size: 12))
                    .foregroundStyle(Color.brandSecondary)
                }
                .padding(12)
                .background(Color.brandSurface)
                .clipShape(RoundedRectangle(cornerRadius: 10))
                .padding(.horizontal, 16)
                .frame(maxHeight: .infinity, alignment: .top)
            }
        }
        .sheet(isPresented: $coordinator.showsSettings) {
            SettingsView(model: SettingsViewModel(config: config, auth: auth)) {
                workspace.reload()
            }
            .presentationDetents([.large])
        }
        .onChange(of: showsLogin) { _, login in
            if login { workspaceOpened = false }
        }
        .onChange(of: config.server) { _, _ in
            // 显式切服换 origin，不复用旧服务器的 WebView 现场。
            workspaceOpened = false
            workspace.workspacePath = AppConfig.workspacePath
        }
        .onChange(of: auth.isSignedIn) { _, signedIn in
            AicLog.debug("rootview isSignedIn -> \(signedIn) (requiresNativeLogin=\(coordinator.requiresNativeLogin))")
            // 壳层 prop 只服务显式导航；新登录账号默认 /，冷启动存档由 WebViewContainer 独立读取。
            workspace.workspacePath = AppConfig.workspacePath
            if signedIn {
                coordinator.didSignIn()
            }
        }
        .onChange(of: coordinator.requiresNativeLogin) { _, required in
            AicLog.debug("rootview requiresNativeLogin -> \(required)")
        }
        .onReceive(NotificationCenter.default.publisher(for: UIApplication.didBecomeActiveNotification)) { _ in
            auth.resume()
        }
    }
}
