//
//  PreferenceStore.swift
//  aic-pod · mobile/ios
//
//  设备偏好的真源：主题与语言。
//  设备级持久化（UserDefaults），不按服务器或账号隔离——
//  切服、切账号、退出登录都不清偏好。
//
//  写入只有这一处：原生设置页与网页（aicHost）都走 setTheme / setLanguage，
//  因此两边天然等价；真变了才通知观察者。
//

import Foundation

@MainActor
final class PreferenceStore {
    private enum Key {
        static let theme = "ivec.theme"
        static let language = "ivec.language"
    }

    private let defaults: UserDefaults
    private var observers: [@MainActor (PreferenceKind, String) -> Void] = []

    /// 主题：跟随系统 / 浅色 / 深色。
    private(set) var theme: AppTheme

    /// 界面语言：跟随系统 / 中文 / English。
    private(set) var language: AppLanguage

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        // 旧值 "system" 不再兼容（测试版不保留旧枚举）：认不出来就落回默认。
        theme = AppTheme(rawValue: defaults.string(forKey: Key.theme) ?? "") ?? .auto
        language = AppLanguage(rawValue: defaults.string(forKey: Key.language) ?? "") ?? .system
    }

    /// 当前快照（注入网页 window.aicHost.preferences 用）。
    var snapshot: PreferenceSnapshot {
        PreferenceSnapshot(theme: theme, locale: language)
    }

    /// 观察偏好变化：只在值真的变了时回调（kind + 协议取值）。
    func observe(_ block: @escaping @MainActor (PreferenceKind, String) -> Void) {
        observers.append(block)
    }

    /// 写主题。返回是否真的改了（同值是 no-op，不持久化也不通知）。
    @discardableResult
    func setTheme(_ value: AppTheme) -> Bool {
        guard value != theme else { return false }
        theme = value
        defaults.set(value.rawValue, forKey: Key.theme)
        notify(.theme, value.rawValue)
        return true
    }

    /// 写语言。返回是否真的改了（同值是 no-op，不持久化也不通知）。
    @discardableResult
    func setLanguage(_ value: AppLanguage) -> Bool {
        guard value != language else { return false }
        language = value
        defaults.set(value.rawValue, forKey: Key.language)
        notify(.locale, value.rawValue)
        return true
    }

    private func notify(_ kind: PreferenceKind, _ value: String) {
        for observer in observers {
            observer(kind, value)
        }
    }
}
