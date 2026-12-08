//
//  AppCoordinator.swift
//  aic-pod · mobile/ios
//
//  壳内的总接线：认证管理器、宿主桥与根视图状态都挂在这里。
//  网页只通过 window.aicHost 说话，桥的方法实现集中在本文件。
//

import Foundation

@MainActor
final class AppCoordinator: ObservableObject {
    /// 网页要求回到原生登录页（登出后、或网页发现未登录）。
    @Published var requiresNativeLogin = false
    /// 原生设置弹层：登录页与平台用户菜单共用同一个入口。
    @Published var showsSettings = false
    /// 网页上报的错误（顶部错误条展示）。
    @Published var pageError: String?

    let auth: AuthManager
    let bridge = AicHostBridge()
    /// 设备偏好与服务地址的真源（切服切账号都不清偏好）。
    let config: ServerConfig
    /// 偏好对外接口：网页与原生设置页共用。
    let preferences: PreferenceHub
    private let pageStorage = PageStorage()
    private let watch: WatchConnectivityService

    init(config: ServerConfig) {
        let auth = AuthManager(server: config.server)
        self.auth = auth
        self.config = config
        let hub = PreferenceHub(store: config.preferences)
        self.preferences = hub
        watch = WatchConnectivityService(auth: auth)
        bridge.trustedServer = config.server
        bridge.handler = { [weak self] method, params in
            guard let self else { return [:] }
            AicLog.debug("bridge call \(method)")
            return try await self.handle(method, params)
        }
        auth.onStateChange = { [weak self] state in
            self?.bridge.emit("auth.changed", state.dictionary)
            self?.watch.authStateChanged()
        }
        // 偏好只有一条路径：任何来源（原生设置页 / 网页）改了，
        // 都由这里刷新桥快照并广播事件。
        bridge.applyPreferences(hub.snapshot)
        hub.onChange = { [weak self] kind, value in
            guard let self else { return }
            self.bridge.applyPreferences(self.preferences.snapshot,
                                        change: (kind: kind, value: value))
        }
        auth.restore()
        watch.start()
    }

    /// 平台地址变化：换服务器即换登录档案。
    func switchServer(_ url: URL) {
        bridge.trustedServer = url
        auth.switchServer(url)
        requiresNativeLogin = false
    }

    /// 登录成功后回到工作区。
    func didSignIn() {
        requiresNativeLogin = false
        pageError = nil
    }

    /// 工作区加载失败时的退出登录：服务器不可达，不等服务端吊销，直接清本机登录态回登录页。
    func signOutLocally() async {
        await auth.signOutLocally()
        requiresNativeLogin = true
        pageError = nil
    }

    /// 宿主要求网页跳到某个路径（深链 / 通知）。
    func navigate(_ path: String) {
        bridge.emit("navigate", ["path": path])
    }

    // MARK: - 桥方法

    private func handle(_ method: String, _ params: [String: Any]) async throws -> [String: Any] {
        switch method {
        case "app_info":
            return [
                "version": Bundle.main.shortVersion,
                "platform": "ios",
                "build": Bundle.main.buildNumber
            ]
        case "auth_state":
            return auth.state.dictionary
        case "auth_refresh":
            return try await auth.refresh().dictionary
        case "auth_sign_out":
            await auth.signOut()
            requiresNativeLogin = true
            return ["ok": true]
        case "auth_open_login":
            AicLog.debug("bridge auth_open_login -> requiresNativeLogin = true")
            requiresNativeLogin = true
            return ["ok": true]
        case "account_delete":
            try await auth.deleteAccount(
                codeType: params["code_type"] as? String,
                code: params["code"] as? String
            )
            requiresNativeLogin = true
            return ["ok": true]
        case "settings_open":
            showsSettings = true
            return ["ok": true]
        case "theme_get", "theme_set", "locale_get", "locale_set":
            return try preferences.call(method, params)
        case "page_error":
            pageError = params["message"] as? String
            return ["ok": true]
        case "fs_stat":
            return try pageStorage.stat(path: params["path"] as? String ?? "")
        case "fs_list":
            return try pageStorage.list(path: params["path"] as? String ?? "")
        case "fs_mkdir":
            return try pageStorage.mkdir(path: params["path"] as? String ?? "")
        case "fs_create_file":
            return try pageStorage.createFile(path: params["path"] as? String ?? "")
        case "fs_remove":
            return try pageStorage.remove(path: params["path"] as? String ?? "")
        case "fs_read_chunk":
            return try pageStorage.readChunk(
                path: params["path"] as? String ?? "",
                offset: params["offset"] as? Int ?? 0,
                length: params["length"] as? Int ?? PageStorage.chunkSize
            )
        case "fs_begin_write":
            return try pageStorage.beginWrite(path: params["path"] as? String ?? "")
        case "fs_write_chunk":
            return try pageStorage.writeChunk(
                id: params["id"] as? String ?? "",
                data: params["data"] as? String ?? ""
            )
        case "fs_commit_write":
            return try pageStorage.commitWrite(id: params["id"] as? String ?? "")
        case "fs_abort_write":
            return try pageStorage.abortWrite(id: params["id"] as? String ?? "")
        default:
            AicLog.debug("bridge unsupported method \(method)")
            throw BridgeError.unsupported(method)
        }
    }
}
