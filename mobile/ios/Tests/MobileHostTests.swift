//
//  MobileHostTests.swift
//  aic-pod · mobile/ios
//
//  JS Host 原生桥纯逻辑测试：逻辑路径防逃逸、composite 凭证解析、回包安全序列化、
//  受管文件原语（含符号链接逃逸拦截与稳定错误码）。
//  跑法：bash scripts/test-mobile-host.sh
//

import Foundation

@main
enum MobileHostTests {
    private static var count = 0

    private static func expect(_ condition: @autoclosure () throws -> Bool, _ message: String) {
        count += 1
        do {
            guard try condition() else { preconditionFailure("FAILED: \(message)") }
        } catch {
            preconditionFailure("FAILED: \(message) threw \(error)")
        }
    }

    private static func expectFault(_ code: String, _ message: String, _ body: () throws -> Any) {
        count += 1
        do {
            _ = try body()
            preconditionFailure("FAILED: \(message) expected fault \(code), succeeded")
        } catch let fault as MobileHostFault {
            guard fault.code == code else {
                preconditionFailure("FAILED: \(message) expected \(code), got \(fault.code) (\(fault.message))")
            }
        } catch {
            preconditionFailure("FAILED: \(message) expected MobileHostFault, got \(error)")
        }
    }

    static func main() async throws {
        try testPathsAndCredentials()
        try testEnvelope()
        try testFileStore()
        testModelIdentifier()
        try await testMobileUI()
        print("MobileHostTests passed (\(count) checks)")
    }

    private static func expectAsyncFault(_ code: String, _ message: String, _ body: () async throws -> Void) async {
        count += 1
        do {
            try await body()
            preconditionFailure("FAILED: \(message) expected fault \(code), succeeded")
        } catch let fault as MobileHostFault {
            if fault.code != code {
                preconditionFailure("FAILED: \(message) expected \(code), got \(fault.code) (\(fault.message))")
            }
        } catch {
            preconditionFailure("FAILED: \(message) expected MobileHostFault, got \(error)")
        }
    }

    private static func testMobileUI() async throws {
        let tabsJS = try MobileHostUI.workspaceTabsBody(tabID: 3)
        expect(tabsJS.contains("aicHost.ui") && tabsJS.contains("u.tabs(3)") && tabsJS.contains("JSON.stringify"), "tabs body awaits aicHost.ui.tabs and stringifies")
        let scriptSrc = "return { s: '引号\"和换行\\n' };"
        let scriptJS = try MobileHostUI.workspaceScriptBody(tabID: 2, script: scriptSrc, ctx: ["userId": "u1", "sessionId": "s1", "agentId": "a1"])
        expect(scriptJS.contains("u.exec(2, ") && scriptJS.contains(MobileHostEnvelope.jsStringLiteral(scriptSrc)), "script JS embeds escaped script literal")
        expect(scriptJS.contains("\"sessionId\":\"s1\"") && scriptJS.contains("\"agentId\":\"a1\""), "script JS passes ui callCtx third arg")
        expectFault("invalid_argument", "empty ui script") { try MobileHostUI.workspaceScriptBody(tabID: 0, script: "  ", ctx: [:]) }
        expectFault("invalid_argument", "negative tab_id") { try MobileHostUI.workspaceTabsBody(tabID: -1) }

        var seenTabID = 0
        let tabsResult = try await MobileHostUI.handle(method: "ui_tabs", params: ["tab_id": 4], tabsRunner: { tid in
            seenTabID = tid
            let data = try! JSONSerialization.data(withJSONObject: [["tab_id": tid]])
            return String(data: data, encoding: .utf8)!
        }, scriptRunner: nil)
        expect(seenTabID == 4, "ui_tabs forwards tab_id")
        expect(tabsResult["value_json"] as? String != nil && (tabsResult["value_json"] as? String ?? "").contains("tab_id"), "ui_tabs returns value_json string matching sandbox contract")

        var seenCtx: [String: String] = [:]
        let scriptResult = try await MobileHostUI.handle(method: "ui_script", params: ["tab_id": 0, "script": "return 1", "user_id": "u1", "session_id": "s1", "agent_id": "a1"], tabsRunner: nil, scriptRunner: { tid, scr, ctx in
            seenCtx = ctx
            return "out:\(tid):\(scr)"
        })
        let rawVJ = scriptResult["value_json"] as? String ?? ""
        let decodedContent = (try? JSONSerialization.jsonObject(with: Data(rawVJ.utf8), options: [.fragmentsAllowed])) as? String
        expect(decodedContent == "out:0:return 1", "ui_script returns value_json JSON string")
        expect(seenCtx == ["userId": "u1", "sessionId": "s1", "agentId": "a1"], "ui_script forwards identity ctx")

        await expectAsyncFault("invalid_argument", "ui_script missing script") {
            _ = try await MobileHostUI.handle(method: "ui_script", params: [:], tabsRunner: nil, scriptRunner: { _, _, _ in "" })
        }
        await expectAsyncFault("unsupported", "ui_tabs without runner") {
            _ = try await MobileHostUI.handle(method: "ui_tabs", params: [:], tabsRunner: nil, scriptRunner: nil)
        }
        await expectAsyncFault("internal", "ui_tabs invalid json") {
            _ = try await MobileHostUI.handle(method: "ui_tabs", params: [:], tabsRunner: { _ in "not json" }, scriptRunner: nil)
        }
    }

    private static func testModelIdentifier() {
        expect(resolveDeviceModelIdentifier(environment: ["SIMULATOR_MODEL_IDENTIFIER": "iPhone18,3"], machine: "arm64", fallbackModel: "iPhone") == "iPhone18,3",
               "simulator uses SIMULATOR_MODEL_IDENTIFIER instead of arm64")
        expect(resolveDeviceModelIdentifier(environment: [:], machine: "iPhone17,1", fallbackModel: "iPhone") == "iPhone17,1",
               "real device uses uname.machine identifier")
        expect(resolveDeviceModelIdentifier(environment: ["SIMULATOR_MODEL_IDENTIFIER": ""], machine: "", fallbackModel: "iPhone") == "iPhone",
               "fallback to UIDevice model when both empty")
    }

    private static func testPathsAndCredentials() throws {
        expect(try MobileHostPaths.segments(for: "/") == [], "root segments empty")
        expect(try MobileHostPaths.segments(for: "/a/b.txt") == ["a", "b.txt"], "normal segments")
        for bad in ["", "a/b", "/../a", "/a/..", "/a/./b", "/a//b", "/a/", "/a\0b", "//"] {
            expectFault("invalid_argument", "reject path \(bad)") {
                try MobileHostPaths.segments(for: bad)
            }
        }

        let uid = "0123456789abcdef0123456789abcdef"
        let hostID = uid + "0001"
        let payloadData = try JSONSerialization.data(withJSONObject: ["uid": uid, "ver": 3, "type": "static", "exp": Date().addingTimeInterval(3600).timeIntervalSince1970])
        let payloadB64 = base64URL(payloadData)
        let cred4 = "h1.\(payloadB64).sig2.secret3"
        let composite = "\(hostID).\(cred4)"
        let info = try unwrap(MobileHostCredentialInfo.parse(composite))
        expect(info.hostID == hostID, "hostID parsed")
        expect(info.uid == uid, "uid parsed")
        expect(info.authToken == "h1.\(payloadB64).sig2", "authToken is first 3 JWT segments without secret")
        expect(!info.authToken.contains("secret3"), "authToken never contains secret")

        expect(MobileHostCredentialInfo.parse("\(uid)0000.\(cred4)") == nil, "0000 seq rejected")
        expect(MobileHostCredentialInfo.parse("not-a-host.\(cred4)") == nil, "short host rejected")
        expect(MobileHostCredentialInfo.parse("\(hostID).h1.\(payloadB64).sig2") == nil, "3-part cred rejected")
        expect(MobileHostCredentialInfo.parse("\(hostID).h1.\(payloadB64).sig2.") == nil, "empty secret rejected")

        let version = MobileHostEnvelope.versionWithVPrefix("0.1.0")
        expect(version == "v0.1.0", "version gets v prefix")
        expect(MobileHostEnvelope.versionWithVPrefix("v1.2.3") == "v1.2.3", "existing v preserved")
    }

    private static func testEnvelope() throws {
        let tricky = "quote \" newline \n unicode 中文 </script> U+2028\u{2028}end"
        let json = MobileHostEnvelope.replyObjectJSON(id: "c_1\"};alert(1)//", ok: true, result: ["text": tricky])
        let obj = try JSONSerialization.jsonObject(with: Data(json.utf8)) as? [String: Any]
        expect(obj?["ok"] as? Bool == true, "ok envelope bool")
        expect(obj?["id"] as? String == "c_1\"};alert(1)//", "id safely roundtrips")
        expect((obj?["result"] as? [String: Any])?["text"] as? String == tricky, "result safely roundtrips")

        let errJSON = MobileHostEnvelope.replyObjectJSON(
            id: "c_2", ok: false, errorCode: "permission_denied", errorMessage: "need calendar"
        )
        let errObj = try JSONSerialization.jsonObject(with: Data(errJSON.utf8)) as? [String: Any]
        let err = errObj?["error"] as? [String: Any]
        expect(errObj?["ok"] as? Bool == false && err?["code"] as? String == "permission_denied", "error envelope shape")
    }

    private static func testFileStore() throws {
        let base = FileManager.default.temporaryDirectory
            .appendingPathComponent("mh-store-test-\(UUID().uuidString)", isDirectory: true)
        let root = base.appendingPathComponent("root", isDirectory: true)
        let outside = base.appendingPathComponent("outside", isDirectory: true)
        try FileManager.default.createDirectory(at: outside, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: base) }
        try Data("outside-secret".utf8).write(to: outside.appendingPathComponent("secret.txt"))

        let store = MobileHostFileStore(root: root)
        try store.prepare()

        let initial = try store.stat(path: "/missing.txt")
        expect(initial["kind"] as? String == "none", "missing stat returns kind none")

        let raw = Data("hello world".utf8)
        let w = try store.write(path: "/docs/sub/a.txt", dataBase64: raw.base64EncodedString(), append: false)
        expect(w["size"] as? Int == raw.count, "write returns size and auto-creates parents")

        let r = try store.read(path: "/docs/sub/a.txt")
        expect(Data(base64Encoded: r["dataBase64"] as? String ?? "") == raw, "read roundtrip")
        expect(r["size"] as? Int == raw.count && r["mtimeMs"] != nil, "read returns size and mtimeMs")

        let partial = try store.read(path: "/docs/sub/a.txt", offset: 6, length: 5)
        expect(String(data: Data(base64Encoded: partial["dataBase64"] as? String ?? "")!, encoding: .utf8) == "world", "offset/length read")

        let beyond = try store.read(path: "/docs/sub/a.txt", offset: 999, length: 100)
        expect(beyond["dataBase64"] as? String == "" && beyond["size"] as? Int == raw.count, "offset beyond EOF returns empty data and size")

        let big = Data(repeating: 0x41, count: MobileHostFileStore.maxChunk + 100)
        _ = try store.write(path: "/big.bin", dataBase64: big.base64EncodedString())
        let capped = try store.read(path: "/big.bin")
        expect((capped["dataBase64"] as? String ?? "").count == Data(repeating: 0, count: MobileHostFileStore.maxChunk).base64EncodedString().count, "read length capped at 256KiB")

        let appended = try store.write(path: "/docs/sub/a.txt", dataBase64: Data("!!".utf8).base64EncodedString(), append: true)
        expect(appended["size"] as? Int == raw.count + 2, "append grows file")

        _ = try store.mkdir(path: "/c/d")
        try FileManager.default.createSymbolicLink(
            at: root.appendingPathComponent("link-inside"),
            withDestinationURL: root.appendingPathComponent("docs")
        )
        let escapingLink = root.appendingPathComponent("link-outside")
        try FileManager.default.createSymbolicLink(at: escapingLink, withDestinationURL: outside)

        let listing = try store.list(path: "/")
        let entries = listing["entries"] as? [[String: Any]] ?? []
        let names = entries.compactMap { $0["name"] as? String }
        expect(names == names.sorted(), "list sorted by name")
        expect(entries.first(where: { $0["name"] as? String == "link-outside" })?["kind"] as? String == "symlink", "symlink kind in list")

        // 路径与符号链接逃逸：一律拒绝且不回传原生路径
        for badPath in ["/../outside/secret.txt", "/docs/../../outside/secret.txt", "/link-outside/secret.txt", "/link-outside"] {
            let result = Result { try store.read(path: badPath) }
            switch result {
            case .success:
                preconditionFailure("escape read succeeded for \(badPath)")
            case .failure(let err):
                guard let fault = err as? MobileHostFault else { preconditionFailure("non-fault \(err)") }
                expect(fault.code == "permission_denied" || fault.code == "invalid_argument" || fault.code == "not_found", "escape read stable code \(fault.code)")
                expect(!fault.message.contains(root.path), "error message contains no native path")
            }
            expectFaultAny { try store.write(path: badPath, dataBase64: Data("x".utf8).base64EncodedString()) }
        }
        expectFault("invalid_argument", "write root rejected") { try store.write(path: "/", dataBase64: "") }

        // list 错误码
        expectFault("not_found", "list missing dir") { try store.list(path: "/nope") }
        expectFault("invalid_argument", "list file") { try store.list(path: "/docs/sub/a.txt") }

        // remove 语义
        expectFault("invalid_argument", "non-recursive non-empty remove") { try store.remove(path: "/docs", recursive: false) }
        expectFault("not_found", "remove missing") { try store.remove(path: "/does-not-exist") }
        expectFault("invalid_argument", "remove root") { try store.remove(path: "/") }
        expect(try store.remove(path: "/docs", recursive: true)["ok"] as? Bool == true, "recursive remove")

        // move 语义（目标父目录已由 fs_mkdir 建好在 /c/d）
        expect(try store.move(src: "/big.bin", dst: "/c/d/moved.bin")["ok"] as? Bool == true, "move ok")
        expect(try store.stat(path: "/big.bin")["kind"] as? String == "none", "move removed src")
        expectFault("not_found", "move missing src") { try store.move(src: "/big.bin", dst: "/c/d/again") }
        _ = try store.write(path: "/c/d/other.bin", dataBase64: Data("z".utf8).base64EncodedString())
        expectFault("invalid_argument", "move to existing dst") { try store.move(src: "/c/d/moved.bin", dst: "/c/d/other.bin") }

        // 序列化结果绝不携带原生路径
        let finalList = try JSONSerialization.data(withJSONObject: try store.list(path: "/"))
        expect(!String(decoding: finalList, as: UTF8.self).contains(base.path), "list payload has no native paths")
    }

    private static func expectFaultAny(_ body: () throws -> Any) {
        count += 1
        do {
            _ = try body()
            preconditionFailure("expected write fault, succeeded")
        } catch let fault as MobileHostFault {
            precondition(["invalid_argument", "permission_denied", "not_found"].contains(fault.code), "unexpected code \(fault.code)")
        } catch {
            preconditionFailure("unexpected error \(error)")
        }
    }

    private static func base64URL(_ data: Data) -> String {
        data.base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }

    private static func unwrap<T>(_ value: T?) throws -> T {
        guard let value else { throw MobileHostFault.internalError("expected non-nil") }
        return value
    }
}
