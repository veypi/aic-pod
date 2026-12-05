//
//  Preferences.swift
//  aic-pod · mobile/ios
//
//  设备级偏好：主题与语言。
//  取值与 aicHost 的 window.aicHost.preferences 完全一致：
//    theme  = auto | light | dark
//    locale = system | zh-CN | en-US
//
//  偏好是设备级的：切服务器、切账号都不清。
//  壳是唯一事实源——原生设置页与网页设置写的是同一份值。
//

import Foundation

/// 主题：跟随系统 / 浅色 / 深色。
enum AppTheme: String, CaseIterable, Identifiable {
    case auto
    case light
    case dark

    var id: String { rawValue }

    /// 展示名（本地化 key）。
    var titleKey: String {
        switch self {
        case .auto: return "settings.follow_system"
        case .light: return "settings.light"
        case .dark: return "settings.dark"
        }
    }
}

/// 界面语言：跟随系统 / 中文 / English。
enum AppLanguage: String, CaseIterable, Identifiable {
    case system
    /// 语言码与 client-bridge/l10n.json 的键一致。
    case zh = "zh-CN"
    case en = "en-US"

    var id: String { rawValue }

    /// 展示名（本地化 key）。
    var titleKey: String {
        switch self {
        case .system: return "settings.follow_system"
        case .zh: return "settings.chinese"
        case .en: return "settings.english"
        }
    }

    /// 系统语言 → 界面语言：zh* 用中文，其余一律英文。
    /// 与 Web / Desktop 的判定一致（法文、德文等不再落成中文）。
    static func resolve(systemLanguageCode: String?) -> AppLanguage {
        let code = (systemLanguageCode ?? "").lowercased()
        return code.hasPrefix("zh") ? .zh : .en
    }
}

/// 偏好维度（主题 / 语言）：事件名由它派生，三端一致。
enum PreferenceKind: String {
    case theme
    case locale

    /// 宿主 → 页面事件名。
    var eventName: String { "\(rawValue).changed" }
}

/// 设备级偏好快照：注入网页与桥回执都用它。
struct PreferenceSnapshot: Equatable {
    var theme: AppTheme
    var locale: AppLanguage

    /// 默认值：跟随系统 + 跟随系统。
    static let `default` = PreferenceSnapshot(theme: .auto, locale: .system)

    /// 注入网页 window.aicHost.preferences 的内容。
    var dictionary: [String: String] {
        ["theme": theme.rawValue, "locale": locale.rawValue]
    }

    /// 稳定的 JSON 字面量（键序固定：theme 在前，locale 在后）。
    /// 注入脚本与页面同步都用它，避免字典序不定导致快照抖动。
    var jsonLiteral: String {
        "{\"theme\":\(PreferenceSnapshot.jsonString(theme.rawValue)),"
            + "\"locale\":\(PreferenceSnapshot.jsonString(locale.rawValue))}"
    }

    /// JSON 字符串字面量（含引号与转义）。
    static func jsonString(_ value: String) -> String {
        guard let data = try? JSONSerialization.data(withJSONObject: value, options: [.fragmentsAllowed]),
              let text = String(data: data, encoding: .utf8) else {
            return "\"\""
        }
        return text
    }

    /// 解析主题：合法值返回主题，非法值 nil。
    /// 白名单只有 auto / light / dark；旧值 system 已被 auto 取代，不再兼容。
    static func parseTheme(_ raw: String) -> AppTheme? {
        AppTheme(rawValue: raw)
    }

    /// 解析语言：合法值返回语言，非法值 nil。
    static func parseLocale(_ raw: String) -> AppLanguage? {
        AppLanguage(rawValue: raw)
    }
}

/// 偏好方法（theme_get / theme_set / locale_get / locale_set）的参数解析。
/// 白名单之外的取值一律拒绝，不静默回退。
enum PreferenceCommand {
    /// theme_set 的参数：{value: auto|light|dark}。
    static func theme(from params: [String: Any]) throws -> AppTheme {
        guard let raw = params["value"] as? String,
              let theme = PreferenceSnapshot.parseTheme(raw) else {
            throw BridgeError.invalidValue(method: "theme_set", value: describe(params["value"]))
        }
        return theme
    }

    /// locale_set 的参数：{value: system|zh-CN|en-US}。
    static func locale(from params: [String: Any]) throws -> AppLanguage {
        guard let raw = params["value"] as? String,
              let language = PreferenceSnapshot.parseLocale(raw) else {
            throw BridgeError.invalidValue(method: "locale_set", value: describe(params["value"]))
        }
        return language
    }

    private static func describe(_ value: Any?) -> String {
        guard let value else { return "missing" }
        return value is String ? value as! String : String(describing: value)
    }
}
