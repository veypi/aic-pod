//
//  PreferenceHub.swift
//  aic-pod · mobile/ios
//
//  偏好的对外接口：网页（aicHost）与原生设置页共用一条路径。
//  壳是唯一事实源——网页读到的是壳里的值，网页改的也落到壳里。
//
//  只用 Foundation：不依赖 WebKit / SwiftUI，便于单测。
//

import Foundation

/// 偏好读写入口。方法名与 aicHost 协议一致。
@MainActor
final class PreferenceHub {
    let store: PreferenceStore

    /// 偏好真变了（网页改或原生改都走这里）→ 宿主刷新桥快照并广播事件。
    var onChange: (@MainActor (PreferenceKind, String) -> Void)?

    init(store: PreferenceStore) {
        self.store = store
        store.observe { [weak self] kind, value in
            self?.onChange?(kind, value)
        }
    }

    /// 当前偏好快照（注入网页 window.aicHost.preferences）。
    var snapshot: PreferenceSnapshot { store.snapshot }

    /// 桥方法：theme_get / theme_set / locale_get / locale_set。
    /// 参数与返回都是 {value}；非法取值直接抛错（reject），不静默回退。
    func call(_ method: String, _ params: [String: Any]) throws -> [String: Any] {
        switch method {
        case "theme_get":
            return ["value": store.theme.rawValue]
        case "theme_set":
            let theme = try PreferenceCommand.theme(from: params)
            store.setTheme(theme)
            return ["value": store.theme.rawValue]
        case "locale_get":
            return ["value": store.language.rawValue]
        case "locale_set":
            let language = try PreferenceCommand.locale(from: params)
            store.setLanguage(language)
            return ["value": store.language.rawValue]
        default:
            throw BridgeError.unsupported(method)
        }
    }
}
