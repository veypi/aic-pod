//
//  PreferencesTests.swift
//  aic-pod · mobile/ios
//
//  设备偏好回归：值域白名单、no-op 语义、设备级持久化、
//  桥快照注入、事件同步。
//
//  跑法见 scripts/test-preferences.sh（swiftc 直接编这几份源码）。
//

import Foundation

@main
enum PreferencesTests {
    private static var count = 0

    private static func expect(_ condition: @autoclosure () throws -> Bool, _ message: String) {
        count += 1
        var ok = false
        do {
            ok = try condition()
        } catch {
            ok = false
        }
        precondition(ok, message)
    }

    /// 独立的 UserDefaults 套件：测试之间互不污染。
    private static func makeDefaults() -> UserDefaults {
        let suite = "aic.preference.tests.\(UUID().uuidString)"
        guard let defaults = UserDefaults(suiteName: suite) else {
            preconditionFailure("cannot create test defaults")
        }
        defaults.removePersistentDomain(forName: suite)
        return defaults
    }

    @MainActor
    private static func run() throws {
        // MARK: 值域白名单

        expect(PreferenceSnapshot.parseTheme("auto") == .auto, "auto must be a valid theme")
        expect(PreferenceSnapshot.parseTheme("light") == .light, "light must be a valid theme")
        expect(PreferenceSnapshot.parseTheme("dark") == .dark, "dark must be a valid theme")
        expect(PreferenceSnapshot.parseTheme("system") == nil,
               "old theme value 'system' must not be accepted (auto replaces it)")
        expect(PreferenceSnapshot.parseTheme("Dark") == nil, "theme matching must be exact")
        expect(PreferenceSnapshot.parseTheme("") == nil, "empty theme must be rejected")

        expect(PreferenceSnapshot.parseLocale("system") == .system, "system must be a valid locale")
        expect(PreferenceSnapshot.parseLocale("zh-CN") == .zh, "zh-CN must be a valid locale")
        expect(PreferenceSnapshot.parseLocale("en-US") == .en, "en-US must be a valid locale")
        expect(PreferenceSnapshot.parseLocale("zh") == nil, "locale must use the exact BCP-47 code")
        expect(PreferenceSnapshot.parseLocale("en") == nil, "locale must use the exact BCP-47 code")

        // MARK: 系统语言 → 界面语言（zh* 中文，其余英文）

        expect(AppLanguage.resolve(systemLanguageCode: "zh") == .zh, "zh resolves to Chinese")
        expect(AppLanguage.resolve(systemLanguageCode: "zh-Hans") == .zh, "zh-Hans resolves to Chinese")
        expect(AppLanguage.resolve(systemLanguageCode: "ZH") == .zh, "zh matching ignores case")
        expect(AppLanguage.resolve(systemLanguageCode: "en") == .en, "en resolves to English")
        expect(AppLanguage.resolve(systemLanguageCode: "fr") == .en, "fr resolves to English, not Chinese")
        expect(AppLanguage.resolve(systemLanguageCode: "de") == .en, "de resolves to English")
        expect(AppLanguage.resolve(systemLanguageCode: nil) == .en, "unknown system language resolves to English")

        // MARK: PreferenceCommand：非法值必须 reject

        expect(throwsBridgeError { _ = try PreferenceCommand.theme(from: ["value": "system"]) },
               "theme_set must reject a value outside the whitelist")
        expect(throwsBridgeError { _ = try PreferenceCommand.theme(from: ["value": 42]) },
               "theme_set must reject a non-string value")
        expect(throwsBridgeError { _ = try PreferenceCommand.theme(from: [:]) },
               "theme_set must reject a missing value")
        expect(throwsBridgeError { _ = try PreferenceCommand.locale(from: ["value": "fr-FR"]) },
               "locale_set must reject a value outside the whitelist")

        // MARK: 存储：同值 no-op、真值持久化、设备级

        let defaults = makeDefaults()
        let store = PreferenceStore(defaults: defaults)
        expect(store.theme == .auto, "default theme is auto")
        expect(store.language == .system, "default locale is system")

        var events: [(PreferenceKind, String)] = []
        store.observe { kind, value in
            events.append((kind, value))
        }

        expect(store.setTheme(.dark), "changing theme must report a change")
        expect(store.theme == .dark, "theme must be updated in memory")
        expect(events.count == 1, "a real change must notify observers once")
        expect(events.first?.0 == .theme, "theme change must report the theme kind")
        expect(events.first?.1 == "dark", "theme change must report the protocol value")

        expect(!store.setTheme(.dark), "setting the same theme must be a no-op")
        expect(events.count == 1, "a no-op must not notify observers")

        expect(store.setLanguage(.en), "changing locale must report a change")
        expect(events.count == 2, "locale change must notify observers once")
        expect(events.last?.0 == .locale, "locale change must report the locale kind")
        expect(events.last?.1 == "en-US", "locale change must report the protocol value")

        expect(!store.setLanguage(.en), "setting the same locale must be a no-op")
        expect(events.count == 2, "a no-op locale write must not notify observers")

        // 重新打开 App（新的 store 实例）后仍是同一份偏好：设备级持久化。
        let reopened = PreferenceStore(defaults: defaults)
        expect(reopened.theme == .dark, "theme must survive a restart")
        expect(reopened.language == .en, "locale must survive a restart")

        // 切服 / 切账号不清偏好：偏好键与服务器无关，换一份 defaults 也不清。
        let otherDefaults = makeDefaults()
        let other = PreferenceStore(defaults: otherDefaults)
        expect(other.theme == .auto, "a fresh device starts at the default theme")
        other.setTheme(.light)
        expect(PreferenceStore(defaults: defaults).theme == .dark,
               "preferences are device-level: writing one suite must not clear another")

        // MARK: 桥方法：{value} 进出、非法 reject

        let hub = PreferenceHub(store: PreferenceStore(defaults: makeDefaults()))
        var hubEvents: [(PreferenceKind, String)] = []
        hub.onChange = { kind, value in
            hubEvents.append((kind, value))
        }

        expect(try hub.call("theme_get", [:])["value"] as? String == "auto",
               "theme_get must return the current theme as {value}")
        expect(try hub.call("locale_get", [:])["value"] as? String == "system",
               "locale_get must return the current locale as {value}")

        expect(try hub.call("theme_set", ["value": "dark"])["value"] as? String == "dark",
               "theme_set must return the applied value as {value}")
        expect(hub.snapshot.theme == .dark, "theme_set must update the shell state")
        expect(hubEvents.count == 1, "theme_set must broadcast the change")
        expect(hubEvents.first?.0 == .theme, "theme_set broadcasts the theme kind")
        expect(hubEvents.first?.1 == "dark", "theme_set broadcasts the protocol value")

        expect(try hub.call("theme_set", ["value": "dark"])["value"] as? String == "dark",
               "a no-op theme_set still returns the current value")
        expect(hubEvents.count == 1, "a no-op theme_set must not broadcast")

        expect(try hub.call("locale_set", ["value": "zh-CN"])["value"] as? String == "zh-CN",
               "locale_set must return the applied value as {value}")
        expect(hub.snapshot.locale == .zh, "locale_set must update the shell state")
        expect(hubEvents.count == 2, "locale_set must broadcast the change")
        expect(hubEvents.last?.0 == .locale, "locale_set broadcasts the locale kind")
        expect(hubEvents.last?.1 == "zh-CN", "locale_set broadcasts the protocol value")

        expect(throwsBridgeError { _ = try hub.call("theme_set", ["value": "system"]) },
               "theme_set must reject a value outside the whitelist")
        expect(throwsBridgeError { _ = try hub.call("locale_set", ["value": "fr"]) },
               "locale_set must reject a value outside the whitelist")
        expect(throwsBridgeError { _ = try hub.call("theme_nope", [:]) },
               "an unknown preference method must reject")

        // MARK: 事件名（宿主 → 页面）

        expect(PreferenceKind.theme.eventName == "theme.changed", "theme event name")
        expect(PreferenceKind.locale.eventName == "locale.changed", "locale event name")

        // MARK: 注入脚本：快照必须是当前偏好

        let snapshot = PreferenceSnapshot(theme: .light, locale: .zh)
        let script = AicHostBridge.script(preferences: snapshot)
        expect(script.contains("preferences: {\"theme\":\"light\",\"locale\":\"zh-CN\"}"),
               "the injected script must carry the current preference snapshot")
        expect(script.contains("theme: true"), "theme capability must be true")
        expect(script.contains("locale: true"), "locale capability must be true")
        expect(script.contains("screenshot: true"), "native WebView screenshot capability must be true")
        expect(script.contains("__aicHostSetPreferences"),
               "the injected script must expose the preference sync hook")
        expect(!script.contains("theme: false"), "theme capability must not stay false")
        expect(!script.contains("locale: false"), "locale capability must not stay false")

        // MARK: 桥快照同步：改偏好后快照跟着变，事件带 {value}

        let bridge = AicHostBridge()
        let bridgeHub = PreferenceHub(store: PreferenceStore(defaults: makeDefaults()))
        var emitted: [(String, [String: Any])] = []
        bridge.emitter = { event, payload in
            emitted.append((event, payload))
        }
        bridge.applyPreferences(bridgeHub.snapshot)
        bridgeHub.onChange = { [weak bridge] kind, value in
            bridge?.applyPreferences(bridgeHub.snapshot, change: (kind: kind, value: value))
        }
        expect(bridge.preferences == bridgeHub.snapshot, "the bridge starts on the shell snapshot")

        _ = try bridgeHub.call("theme_set", ["value": "light"])
        expect(emitted.count == 1, "a preference change must broadcast one event")
        expect(emitted.first?.0 == "theme.changed", "the event name must be theme.changed")
        expect(emitted.first?.1["value"] as? String == "light", "the event payload must carry {value}")
        expect(bridge.preferences.theme == .light, "the bridge snapshot must follow the shell")

        _ = try bridgeHub.call("locale_set", ["value": "en-US"])
        expect(emitted.count == 2, "a locale change must broadcast one event")
        expect(emitted.last?.0 == "locale.changed", "the event name must be locale.changed")
        expect(emitted.last?.1["value"] as? String == "en-US", "the event payload must carry {value}")
        expect(bridge.preferences.locale == .en, "the bridge snapshot must follow the shell")

        print("PreferencesTests: \(count) passed")
    }

    /// 期望桥方法以非法值 reject（抛错而不是静默回退）。
    private static func throwsBridgeError(_ body: () throws -> Any) -> Bool {
        do {
            _ = try body()
            return false
        } catch is BridgeError {
            return true
        } catch {
            return false
        }
    }

    static func main() throws {
        try MainActor.assumeIsolated {
            try run()
        }
    }
}
