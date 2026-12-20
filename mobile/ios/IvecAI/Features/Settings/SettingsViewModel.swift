//
//  SettingsViewModel.swift
//  aic-pod · mobile/ios
//
//  设置页状态：服务地址、主题、语言、账户。
//

import Foundation
import SwiftUI

@MainActor
final class SettingsViewModel: ObservableObject {
    @Published var serverText: String
    @Published var errorMessage: String?
    /// 协议地址（后台配置；未配置则不显示对应入口）。
    @Published var termsURL: String?
    @Published var privacyURL: String?

    let config: ServerConfig
    let auth: AuthManager

    init(config: ServerConfig, auth: AuthManager) {
        self.config = config
        self.auth = auth
        serverText = config.server.absoluteString
    }

    /// 已登录账号（由原生认证管理器持有）。
    var isSignedIn: Bool { auth.isSignedIn }

    /// 当前账户展示名。
    var currentUserName: String {
        auth.currentUser?.displayName ?? ""
    }

    /// 最近使用的服务器（当前项在最前）。
    var serverHistory: [URL] { config.serverHistory }

    /// 服务地址是否可用。
    var serverIsValid: Bool { normalizedServerURL != nil }

    private var normalizedServerURL: URL? {
        guard let url = URL(string: normalizedServerText) else { return nil }
        return ServerHistory.normalize(url)
    }

    /// 去掉输入里可能混入的空格（iOS 键盘常在冒号后补空格）。
    var normalizedServerText: String {
        serverText.replacingOccurrences(of: " ", with: "").trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// 保存服务地址（换地址即换登录档案，旧服务器档案保留）。
    func saveServer() {
        guard let url = normalizedServerURL else {
            errorMessage = config.t("settings.invalid_server")
            return
        }
        config.server = url
        serverText = url.absoluteString
        errorMessage = nil
    }

    /// 点击历史项即切换，不需要再手输一次地址。
    func selectServer(_ url: URL) {
        serverText = url.absoluteString
        saveServer()
    }

    /// 主题：唯一真源在 config，网页改了原生这边也跟着变。
    var theme: AppTheme { config.theme }

    /// 界面语言：唯一真源在 config，网页改了原生这边也跟着变。
    var language: AppLanguage { config.language }

    func saveTheme(_ value: AppTheme) {
        config.setTheme(value)
    }

    func saveLanguage(_ value: AppLanguage) {
        config.setLanguage(value)
    }

    /// 读取两份协议地址（用户协议 / 隐私政策）。
    func loadLegalLinks() async {
        do {
            let docs = try await LegalDocuments.fetch(server: config.server)
            termsURL = docs.first(where: { $0.kind == .terms })?.url
            privacyURL = docs.first(where: { $0.kind == .privacy })?.url
        } catch {
            termsURL = nil
            privacyURL = nil
        }
    }

    /// 退出登录：吊销服务端会话并清本机凭据。
    func signOut() async {
        await auth.signOut()
    }

}
