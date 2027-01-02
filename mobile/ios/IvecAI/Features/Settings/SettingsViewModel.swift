//
//  SettingsViewModel.swift
//  aic-pod · mobile/ios
//
//  设置页状态：服务地址、主题、语言、账户、系统权限。
//

import AVFAudio
import CoreBluetooth
import EventKit
import Foundation
import SwiftUI
import UIKit

enum ShellPermissionKind: String, CaseIterable, Identifiable {
    case microphone
    case bluetooth
    case calendar

    var id: String { rawValue }

    var titleKey: String {
        switch self {
        case .microphone: return "settings.perm_microphone"
        case .bluetooth: return "settings.perm_bluetooth"
        case .calendar: return "settings.perm_calendar"
        }
    }
}

enum ShellPermissionStatus {
    case granted
    case undetermined
    case denied
}

@MainActor
final class SettingsViewModel: ObservableObject {
    @Published var serverText: String
    @Published var errorMessage: String?
    /// 协议地址（后台配置；未配置则不显示对应入口）。
    @Published var termsURL: String?
    @Published var privacyURL: String?
    @Published private(set) var permissionStatuses: [ShellPermissionKind: ShellPermissionStatus] = [:]
    @Published var permissionBusy = false

    let config: ServerConfig
    let auth: AuthManager
    private let calendarStore = EKEventStore()
    private var bluetoothProbe: BluetoothPermissionProbe?
    private var autoRequestedPermissions = false

    init(config: ServerConfig, auth: AuthManager) {
        self.config = config
        self.auth = auth
        serverText = config.server.absoluteString
        for kind in ShellPermissionKind.allCases {
            permissionStatuses[kind] = .undetermined
        }
        refreshPermissions()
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

    // MARK: - 系统权限

    func permissionStatus(_ kind: ShellPermissionKind) -> ShellPermissionStatus {
        permissionStatuses[kind] ?? .undetermined
    }

    /// 只读检查系统权限状态；蓝牙用 CBManager.authorization，不实例化 CBCentralManager。
    func refreshPermissions() {
        switch AVAudioApplication.shared.recordPermission {
        case .granted:
            permissionStatuses[.microphone] = .granted
        case .undetermined:
            permissionStatuses[.microphone] = .undetermined
        default:
            permissionStatuses[.microphone] = .denied
        }

        switch CBManager.authorization {
        case .allowedAlways:
            permissionStatuses[.bluetooth] = .granted
        case .notDetermined:
            permissionStatuses[.bluetooth] = .undetermined
        default:
            permissionStatuses[.bluetooth] = .denied
        }

        switch EKEventStore.authorizationStatus(for: .event) {
        case .fullAccess:
            permissionStatuses[.calendar] = .granted
        case .notDetermined:
            permissionStatuses[.calendar] = .undetermined
        default:
            // 与 MobileHostCapabilities 一致：只认 fullAccess，writeOnly 不足以读日程。
            permissionStatuses[.calendar] = .denied
        }
    }

    /// 每次打开设置页最多自动申请一轮：只对从未决定（undetermined）的权限逐个弹系统框，
    /// 用户拒绝后状态变为 denied，后续不再自动打扰。
    func requestUndeterminedPermissionsOnce() async {
        guard !autoRequestedPermissions else { return }
        autoRequestedPermissions = true
        for kind in ShellPermissionKind.allCases where permissionStatus(kind) == .undetermined {
            await requestPermission(kind)
        }
    }

    func requestPermission(_ kind: ShellPermissionKind) async {
        guard !permissionBusy else { return }
        permissionBusy = true
        defer {
            permissionBusy = false
            refreshPermissions()
        }
        switch kind {
        case .microphone:
            await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
                AVAudioApplication.requestRecordPermission { _ in
                    continuation.resume()
                }
            }
        case .calendar:
            if EKEventStore.authorizationStatus(for: .event) == .notDetermined {
                _ = try? await calendarStore.requestFullAccessToEvents()
            }
        case .bluetooth:
            if CBManager.authorization == .notDetermined {
                await requestBluetoothAccess()
            }
        }
    }

    func openPermissionSettings() {
        guard let url = URL(string: UIApplication.openSettingsURLString) else { return }
        UIApplication.shared.open(url)
    }

    private func requestBluetoothAccess() async {
        await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
            let probe = BluetoothPermissionProbe {
                self.bluetoothProbe = nil
                continuation.resume()
            }
            bluetoothProbe = probe
        }
    }
}

/// 蓝牙系统授权弹窗只能由创建 CBCentralManager 触发；
/// 请求结束后立即释放 central，避免长期持有扫描管理器。
private final class BluetoothPermissionProbe: NSObject, CBCentralManagerDelegate {
    private var central: CBCentralManager?
    private var onDone: (() -> Void)?

    init(onDone: @escaping () -> Void) {
        self.onDone = onDone
        super.init()
        central = CBCentralManager(delegate: self, queue: .main)
        DispatchQueue.main.asyncAfter(deadline: .now() + 60) { [weak self] in
            self?.finish()
        }
    }

    func centralManagerDidUpdateState(_ central: CBCentralManager) {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            if CBManager.authorization == .notDetermined || central.state == .unknown { return }
            self.finish()
        }
    }

    private func finish() {
        central = nil
        let done = onDone
        onDone = nil
        done?()
    }
}
