//
//  AppCoordinator.swift
//  aic-pod · mobile/ios
//
//  壳内的总接线：认证管理器、宿主桥与根视图状态都挂在这里。
//  网页只通过 window.aicHost 说话，桥的方法实现集中在本文件。
//

import Foundation
import WebKit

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
    private let mobileHost: MobileHostLifecycleController
    private let nearbyTransport = NearbyBLETransport()
    private var nearbyService: NearbyConfigurationService?
    private var nearbyServer: URL?

    init(config: ServerConfig) {
        let auth = AuthManager(server: config.server)
        self.auth = auth
        self.config = config
        self.mobileHost = MobileHostLifecycleController(auth: auth)
        let hub = PreferenceHub(store: config.preferences)
        self.preferences = hub
        watch = WatchConnectivityService(auth: auth)
        mobileHost.runtime.setNearbyRelay({ [weak self] envelope in
            guard let self else { throw NearbyError.unavailable("nearby service was released") }
            return try await self.currentNearbyService().relay(envelope)
        })
        mobileHost.runtime.setNearbyAttached { [weak self] in
            self?.nearbyService?.attachedPresence() ?? []
        }
        mobileHost.onHostIDResolved = { hostID in
            AicHostBridge.nativeHostID = hostID
        }
        mobileHost.runtime.setUIBridgeHandlers(tabs: { [weak self] tabID in
            guard let self else { throw MobileHostFault.unavailable("app coordinator released") }
            return try await self.evalWorkspaceJS(MobileHostUI.workspaceTabsBody(tabID: tabID))
        }, script: { [weak self] tabID, script in
            guard let self else { throw MobileHostFault.unavailable("app coordinator released") }
            return try await self.evalWorkspaceJS(MobileHostUI.workspaceScriptBody(tabID: tabID, script: script))
        });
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
        mobileHost.startObserving()
        auth.restore()
        watch.start()
    }

    /// 在工作区 WebView 页面世界（.page）执行 async 函数体并等待结果（arguments 恒传空字典，参数内联为字面量）。
    private func evalWorkspaceJS(_ body: String) async throws -> String {
        guard let webView = bridge.webView else {
            throw MobileHostFault.unavailable("workspace WebView is not ready")
        }
        do {
            let value = try await webView.callAsyncJavaScript(body, arguments: [:], in: nil, contentWorld: .page)
            guard let s = value as? String else {
                throw MobileHostFault.internalError("workspace UI bridge returned non-string result")
            }
            return s
        } catch let fault as MobileHostFault {
            throw fault
        } catch {
            throw MobileHostFault.unavailable("workspace UI bridge error: \(error.localizedDescription)")
        }
    }

    /// 平台地址变化：换服务器即换登录档案。
    func switchServer(_ url: URL) {
        mobileHost.stop()
        nearbyService?.closeAll()
        nearbyService = nil
        nearbyServer = nil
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
        mobileHost.stop()
        nearbyService?.closeAll()
        await auth.signOutLocally()
        requiresNativeLogin = true
        pageError = nil
    }

    /// 宿主要求网页跳到某个路径（深链 / 通知）。
    func navigate(_ path: String) {
        bridge.emit("navigate", ["path": path])
    }

    // MARK: - 桥方法

    /// 当前可见 WebView 位图；格式与 Desktop.Screenshot 一致，前端统一裁剪和编码。
    private func captureScreenshot() async throws -> [String: Any] {
        guard let webView = bridge.webView else {
            throw BridgeError.captureFailed("screenshot: webview is not ready")
        }
        let image = try await webView.takeSnapshot(configuration: nil)
        guard let data = image.pngData() else {
            throw BridgeError.captureFailed("screenshot: PNG encoding failed")
        }
        return [
            "data_url": "data:image/png;base64,\(data.base64EncodedString())",
            "width": Int((image.size.width * image.scale).rounded()),
            "height": Int((image.size.height * image.scale).rounded()),
        ]
    }

    private func currentNearbyService() -> NearbyConfigurationService {
        if let nearbyService, nearbyServer == auth.server {
            return nearbyService
        }
        nearbyService?.closeAll()
        let server = auth.server
        let platform = NearbyPlatformClient(server: server, accessToken: { [weak self] in
            guard let self else { throw AuthError.notSignedIn }
            return try await self.auth.accessToken()
        })
        let service = NearbyConfigurationService(transport: nearbyTransport, platform: platform)
        nearbyService = service
        nearbyServer = server
        return service
    }

    private func handle(_ method: String, _ params: [String: Any]) async throws -> [String: Any] {
        switch method {
        case "app_info":
            return [
                "version": Bundle.main.shortVersion,
                "platform": "ios",
                "build": Bundle.main.buildNumber,
                "nearby_server_origin": ServerOrigin.canonical(for: auth.server) ?? auth.server.absoluteString
            ]
        case "auth_state":
            return auth.state.dictionary
        case "auth_refresh":
            return try await auth.refresh().dictionary
        case "auth_sign_out":
            nearbyService?.closeAll()
            await auth.signOut()
            requiresNativeLogin = true
            return ["ok": true]
        case "auth_open_login":
            // 网页看到过期 / 缺失 Cookie 时，先用原生 refresh 票据恢复；只有服务端
            // 明确判定会话失效才回登录页，断网或瞬时 5xx 不得把用户踢出去。
            if auth.isSignedIn {
                do {
                    _ = try await auth.refresh()
                    requiresNativeLogin = false
                    pageError = nil
                } catch {
                    if auth.isSignedIn {
                        pageError = config.errorText(error)
                    } else {
                        requiresNativeLogin = true
                    }
                }
            } else {
                requiresNativeLogin = true
            }
            return ["ok": true]
        case "screenshot":
            return try await captureScreenshot()
        case "nearby_scan":
            let timeout = params["timeout"] as? TimeInterval ?? 5
            return ["devices": try await currentNearbyService().scan(timeout: timeout)]
        case "nearby_configure":
            let network = params["network"] as? [String: String]
            return try await currentNearbyService().configure(
                device: NearbyDiscoveredDevice(
                    discoveryID: params["discovery_id"] as? String ?? "",
                    transport: params["transport"] as? String ?? "ble",
                    deviceUUID: params["device_uuid"] as? String ?? "",
                    name: params["name"] as? String ?? "AIC Device"
                ),
                mode: params["mode"] as? String ?? "direct",
                parentHostID: params["parent_host_id"] as? String ?? "",
                lifetimeSeconds: (params["lifetime_seconds"] as? NSNumber)?.int64Value ?? 0,
                serverOrigin: params["server_origin"] as? String ?? "",
                network: network
            )
        case "nearby_detach":
            currentNearbyService().detach(hostID: params["host_id"] as? String ?? "")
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
        case "tab_session_save":
            // 壳内标签会话（注入脚本直接上报）：只在已登录时保存，归属取原生当前 uid。
            if auth.isSignedIn, let uid = auth.state.user?.id {
                TabSessionStore().save(
                    server: auth.server,
                    uid: uid,
                    rawURL: params["url"] as? String ?? "",
                    session: params["session"] as? String ?? ""
                )
            }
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
