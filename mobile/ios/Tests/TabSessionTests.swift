//
//  TabSessionTests.swift
//  标签会话纯逻辑、UserDefaults 隔离与注入脚本恢复/上报行为。
//

import Foundation
import JavaScriptCore

@main
enum TabSessionTests {
    private static var count = 0

    private static func expect(_ condition: @autoclosure () -> Bool, _ message: String) {
        count += 1
        precondition(condition(), message)
    }

    private static func makeDefaults() -> UserDefaults {
        let suite = "aic.tab_session.tests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        return defaults
    }

    private static func testBridgeScript(record: TabSessionRecord) {
        let prefs = PreferenceSnapshot.parseTheme("dark") != nil
            ? PreferenceSnapshot(theme: .dark, locale: .en)
            : .default
        let script = AicHostBridge.script(
            preferences: prefs,
            tabSession: TabSession.bootstrapJSON(record)
        )
        guard let context = JSContext() else { fatalError("cannot create JSContext") }
        let harness = """
        var location = { pathname: '/agents/aic/sessions/s1', search: '?q=1', hash: '#top' };
        var nativeMessages = [];
        function Storage() {}
        Storage.prototype.data = {};
        Storage.prototype.getItem = function (k) { return Object.prototype.hasOwnProperty.call(this.data, k) ? this.data[k] : null; };
        Storage.prototype.setItem = function (k, v) { this.data[k] = String(v); };
        Storage.prototype.removeItem = function (k) { delete this.data[k]; };
        var sessionStorage = new Storage();
        var timer = null;
        function setTimeout(fn, ms) { timer = fn; return 1; }
        function clearTimeout(id) { timer = null; }
        function flushTimer() { var fn = timer; timer = null; if (fn) fn(); }
        function applyHistoryURL(u) {
          var m = /^([^?#]*)(?:\\?([^#]*))?(?:#(.*))?$/.exec(u);
          location.pathname = m[1]; location.search = m[2] ? '?' + m[2] : ''; location.hash = m[3] ? '#' + m[3] : '';
        }
        var history = {
          pushState: function (s, t, u) { if (u) applyHistoryURL(u); },
          replaceState: function (s, t, u) { if (u) applyHistoryURL(u); }
        };
        var window = this;
        window.top = window;
        window.addEventListener = function () {};
        window.webkit = { messageHandlers: { aicHost: { postMessage: function (m) { nativeMessages.push(m); } } } };
        """
        context.evaluateScript(harness)
        context.evaluateScript(script)

        expect(sessionStorageValue(context) == record.session,
               "documentStart script must restore profile sessionStorage before page scripts")
        context.evaluateScript("nativeMessages = []") // 清掉初始化的一次地址上报（其 Promise 回执不影响后续断言）

        // 修改工作副本会触发一次防抖上报；上报值带当前 URL 与 session。
        context.evaluateScript("""
        history.pushState({}, '', '/skills?tab=mine');
        sessionStorage.setItem('aic.profile.session', '{"v":1,"sel":"default","work":null}');
        flushTimer();
        """)
        guard let messages = context.objectForKeyedSubscript("nativeMessages")?.toArray(),
              let last = messages.last as? [String: Any],
              last["method"] as? String == "tab_session_save",
              let params = last["params"] as? [String: Any] else {
            fatalError("tab_session_save was not reported")
        }
        expect(params["url"] as? String == "/skills?tab=mine", "reported URL must include query")
        expect(params["session"] as? String == #"{"v":1,"sel":"default","work":null}"#,
               "reported session must match sessionStorage")

        // 同一文档重复注入不会用旧快照覆盖新工作副本。
        context.evaluateScript(script)
        expect(sessionStorageValue(context) == #"{"v":1,"sel":"default","work":null}"#,
               "re-injection must not overwrite live sessionStorage")
    }

    private static func sessionStorageValue(_ context: JSContext) -> String? {
        context.evaluateScript("sessionStorage.getItem('aic.profile.session')")?.toString()
    }

    static func main() {
        let server = URL(string: "https://ivec-ai.com:443")!
        expect(TabSession.relativePath("/agents/aic/sessions/s1?q=1#p", server: server)
               == "/agents/aic/sessions/s1?q=1#p", "relative workspace URL accepted")
        expect(TabSession.relativePath("https://ivec-ai.com/skills", server: server) == "/skills",
               "same-origin absolute URL normalized")
        for bad in ["", "//evil.com/x", "https://evil.com/x", "http://ivec-ai.com/x",
                    "/login?redirect=%2Fskills", "/logout", "/vb/api/auth/refresh", "/a b"] {
            expect(TabSession.relativePath(bad, server: server) == nil, "rejected URL: \(bad)")
        }

        expect(TabSession.validSessionPayload(""),
               "empty session payload allowed before first profile write")
        let validSession = #"{"v":1,"sel":"default","work":null}"#
        expect(TabSession.validSessionPayload(validSession), "valid v1 session accepted")
        expect(!TabSession.validSessionPayload(#"{"v":2}"#), "wrong session version rejected")

        let defaults = makeDefaults()
        let store = TabSessionStore(defaults: defaults)
        let otherServer = URL(string: "http://localhost:4000")!
        store.save(server: server, uid: "uid-a", rawURL: "/skills?x=1", session: validSession)
        store.save(server: otherServer, uid: "uid-a", rawURL: "/fs", session: "")
        expect(store.load(server: server, uid: "uid-a")?.url == "/skills?x=1", "server+uid record loads")
        expect(store.load(server: server, uid: "uid-b") == nil, "different uid cannot load session")
        expect(store.load(server: otherServer, uid: "uid-a")?.url == "/fs", "records isolated by server origin")
        store.clear(server: server)
        expect(store.load(server: server, uid: "uid-a") == nil, "logout clear removes server session")
        expect(store.load(server: otherServer, uid: "uid-a") != nil, "clear only touches requested server")

        testBridgeScript(record: TabSessionRecord(uid: "uid-a", url: "/agents/aic/sessions/s1?q=1#top",
                                                  session: validSession))

        let root = URL(fileURLWithPath: String(#filePath)).deletingLastPathComponent().deletingLastPathComponent()
        if let source = try? String(contentsOf: root.appendingPathComponent("IvecAI/App/RootView.swift"), encoding: .utf8) {
            expect(source.contains("Button(config.t(\"common.retry\")) { auth.resume() }"),
                   "RootView recovery retry must resume in place, not run cold restore")
            expect(source.contains("if mountsWorkspace"), "RootView must keep opened workspace mounted")
        } else {
            fatalError("cannot read RootView.swift")
        }

        print("TabSessionTests passed (\(count) assertions)")
    }
}
