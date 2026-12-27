//
//  ServerConfig.swift
//  aic-pod · mobile/ios
//
//  服务域名、协议同意等壳侧本地配置。放在 UserDefaults：
//  这些是「这台设备的偏好」，不是凭据；凭据走 Keychain。
//
//  主题与语言在 PreferenceStore（设备级，不按服务器或账号隔离）。
//

import Foundation
import SwiftUI

extension URL {
    /// 拼接站点内的绝对路径（保留斜杠）。
    ///
    /// 不能用 URL.appending(path:)：它把整个字符串当单个路径组件，
    /// 斜杠会被编码成 %2F（/vb/api/config → /%2Fvb%2Fapi%2Fconfig，请求必然 404）。
    func sitePath(_ path: String) -> URL {
        URL(string: path, relativeTo: self)?.absoluteURL ?? self
    }
}

@MainActor
final class ServerConfig: ObservableObject {
    static let shared = ServerConfig()

    private enum Key {
        static let server = "ivec.server"
        static let serverHistory = "ivec.server_history"
        static let consent = "ivec.consent"
    }

    /// 服务域名（协议、登录、工作区都在这里）。
    @Published var server: URL {
        didSet {
            defaults.set(server.absoluteString, forKey: Key.server)
            recordServer(server)
        }
    }

    /// 最近使用的服务器，当前服务器在最前；仅保存 origin，不含凭据。
    @Published private(set) var serverHistory: [URL] = []

    /// 设备偏好真源：主题与语言。
    let preferences: PreferenceStore

    /// 主题：跟随系统 / 浅色 / 深色。
    /// 写入口只有 setTheme（原生设置页与网页共用）。
    @Published private(set) var theme: AppTheme

    /// 界面语言：跟随系统 / 中文 / English。
    /// 写入口只有 setLanguage。
    @Published private(set) var language: AppLanguage

    /// 登录页协议勾选状态：记录同意时间与当时的协议清单。
    @Published var consent: ConsentRecord? {
        didSet {
            if let consent {
                defaults.set(try? JSONEncoder().encode(consent), forKey: Key.consent)
            } else {
                defaults.removeObject(forKey: Key.consent)
            }
        }
    }

    /// 实际生效的语言：跟随系统时按当前区域判定。
    var resolvedLanguage: AppLanguage {
        switch language {
        case .system:
            return .resolve(systemLanguageCode: Locale.current.language.languageCode?.identifier)
        case .zh: return .zh
        case .en: return .en
        }
    }

    /// 取本地化文案（视图里读它，语言变化会触发重绘）。
    func t(_ key: String) -> String {
        L10nStore.text(key, language: resolvedLanguage)
    }

    /// 取带一个占位符的本地化文案。
    func t(_ key: String, _ argument: String) -> String {
        L10nStore.text(key, language: resolvedLanguage, argument)
    }

    /// 错误文案：先按平台业务码（error.<code>，与网页 $err 同一套语义）取本地化文案，
    /// 取不到才用错误自带的描述；两者都空时给通用文案（空文案渲染出来是空白，
    /// 用户只会看到"点了没反应"）。
    func errorText(_ error: Error) -> String {
        if let apple = error as? AppleSignInError {
            switch apple {
            case .cancelled:
                return ""
            case .authorizationFailed:
                return L10nStore.text("error.apple_sign_in_failed", language: resolvedLanguage)
            }
        }
        if let auth = error as? AuthError, let code = auth.businessCode,
           let text = L10nStore.table[resolvedLanguage]?["error.\(code)"], !text.isEmpty {
            return text
        }
        let text = error.localizedDescription
        if text.isEmpty {
            return L10nStore.text("error.unknown", language: resolvedLanguage)
        }
        return text
    }

    private let defaults: UserDefaults

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults

        let raw = defaults.string(forKey: Key.server) ?? ""
        let initial = URL(string: raw) ?? AppConfig.defaultServer
        server = ServerHistory.normalize(initial) ?? AppConfig.defaultServer

        let store = PreferenceStore(defaults: defaults)
        preferences = store
        theme = store.theme
        language = store.language

        if let data = defaults.data(forKey: Key.consent),
           let record = try? JSONDecoder().decode(ConsentRecord.self, from: data) {
            consent = record
        } else {
            consent = nil
        }

        // 偏好真变了才同步给界面：网页改了，原生设置页也跟着变。
        store.observe { [weak self] kind, _ in
            guard let self else { return }
            switch kind {
            case .theme: self.theme = self.preferences.theme
            case .locale: self.language = self.preferences.language
            }
        }
        serverHistory = ServerHistory.decode(defaults.stringArray(forKey: Key.serverHistory) ?? [])
        recordServer(server)
    }

    private func recordServer(_ url: URL) {
        serverHistory = ServerHistory.remember(url, in: serverHistory)
        defaults.set(serverHistory.map(\.absoluteString), forKey: Key.serverHistory)
    }

    /// 写主题。同值是 no-op（不通知、不广播）。
    @discardableResult
    func setTheme(_ value: AppTheme) -> Bool {
        preferences.setTheme(value)
    }

    /// 写语言。同值是 no-op（不通知、不广播）。
    @discardableResult
    func setLanguage(_ value: AppLanguage) -> Bool {
        preferences.setLanguage(value)
    }

    /// 当前偏好快照（注入网页 window.aicHost.preferences 用）。
    var preferenceSnapshot: PreferenceSnapshot {
        preferences.snapshot
    }

    /// 同意记录：勾选时间 + 当时展示的协议清单（合规留痕的本地一半）。
    struct ConsentRecord: Codable, Equatable {
        var agreedAt: Date
        var documents: [LegalDocument]
    }
}
