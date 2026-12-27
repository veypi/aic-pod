//
//  WorkspaceViewModel.swift
//  aic-pod · mobile/ios
//
//  工作区状态：当前服务地址、页面加载状态、宿主桥。
//  登录态在原生认证管理器里，网页不再把令牌交给壳。
//

import Foundation
import SwiftUI

@MainActor
final class WorkspaceViewModel: ObservableObject {
    /// 加载超时：到这个时间还没加载完，就按「连不上服务器」处理，不让遮罩永久挂着。
    private static let loadTimeout: Duration = .seconds(20)

    @Published private(set) var isLoading = true
    @Published private(set) var loadError: String?
    /// 当前工作区路径（底栏切换时整页跳转到对应路由）。
    @Published var workspacePath: String = AppConfig.workspacePath
    /// 每次自增都让 WebView 重新加载当前地址（重试、服务地址变更）。
    @Published private(set) var reloadToken = 0

    let config: ServerConfig
    let auth: AuthManager
    let bridge: AicHostBridge

    private var timeoutTask: Task<Void, Never>?

    init(config: ServerConfig, coordinator: AppCoordinator) {
        self.config = config
        self.auth = coordinator.auth
        self.bridge = coordinator.bridge
        beginLoading()
    }

    /// 工作区地址：服务域名 + 当前路径。
    var workspaceURL: URL {
        config.server.sitePath(workspacePath)
    }

    /// 切换底栏：跳到平台对应路由（/、/skills、/fs）。
    func navigate(to path: String) {
        guard path != workspacePath else { return }
        workspacePath = path
        beginLoading()
    }

    /// 重试 / 服务地址变更后重新加载当前工作区地址（WebViewContainer 取当前页地址）。
    func reload() {
        reloadToken += 1
        beginLoading()
    }

    /// 页面开始加载（含站内整页跳转）：回到加载态并重新计时。
    func loadStarted() {
        beginLoading()
    }

    /// 页面加载完成：撤掉加载遮罩。
    func loadFinished() {
        settle()
        loadError = nil
        isLoading = false
    }

    /// 页面加载失败：显示原因。
    func loadFailed(_ message: String) {
        settle()
        loadError = message
        isLoading = false
    }

    /// 进入加载态并重启超时计时；任何一次加载结束都清掉它。
    private func beginLoading() {
        loadError = nil
        isLoading = true
        timeoutTask?.cancel()
        timeoutTask = Task { [weak self] in
            try? await Task.sleep(for: Self.loadTimeout)
            guard !Task.isCancelled, let self else { return }
            loadError = config.t("native.network_error")
            isLoading = false
        }
    }

    private func settle() {
        timeoutTask?.cancel()
        timeoutTask = nil
    }
}
