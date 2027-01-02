//
//  MobileHostLifecycleController.swift
//  aic-pod · mobile/ios
//
//  把 MobileHostRuntime 接入壳的生命周期：
//  - 认证 ready 且已登录：异步 ensure 设备凭证并启动运行时；
//  - 同一 (serverOrigin, uid) 且运行中不重复重启（token 刷新等 auth.changed 不重启）；
//  - 登出 / 切服：停止 JS runtime、原生 tick 定时器与在途 invoke；
//  - 回前台：立即 tick 一次；若 ensure 曾失败未启动，回前台触发一次重试（带退避，不忙轮询）。
//

import Foundation
import Combine
import UIKit

@MainActor
final class MobileHostLifecycleController {
    private let auth: AuthManager
    let runtime: MobileHostRuntime
    private let ensureClient: MobileHostEnsureClient
    var onHostIDResolved: ((String) -> Void)?

    private var cancellables: Set<AnyCancellable> = []
    private var ensureTask: Task<Void, Never>?
    private var retryTask: Task<Void, Never>?
    private var startedOrigin: String?
    private var startedUID: String?
    private var nextRetryAt: Date = .distantPast
    private var failureCount = 0
    private var pendingForceIssue = false

    init(auth: AuthManager, runtime: MobileHostRuntime? = nil,
         ensureClient: MobileHostEnsureClient? = nil) {
        self.auth = auth
        self.runtime = runtime ?? MobileHostRuntime()
        self.ensureClient = ensureClient ?? MobileHostEnsureClient()
    }

    func startObserving() {
        guard cancellables.isEmpty else { return }
        auth.$isReady
            .combineLatest(auth.$state)
            .sink { [weak self] _, _ in
                Task { @MainActor [weak self] in
                    self?.reconcile()
                }
            }
            .store(in: &cancellables)

        NotificationCenter.default.publisher(for: UIApplication.didBecomeActiveNotification)
            .sink { [weak self] _ in
                Task { @MainActor [weak self] in
                    self?.handleForeground()
                }
            }
            .store(in: &cancellables)

        runtime.$lastStatus
            .sink { [weak self] status in
                Task { @MainActor [weak self] in
                    self?.handleRuntimeStatus(status)
                }
            }
            .store(in: &cancellables)

        // 启动时主动对齐一次当前状态（冷启动已恢复成功的场景）。
        reconcile()
    }

    /// 显式停止（切服、本地登出等立即调用，不等异步流）。
    func stop() {
        ensureTask?.cancel()
        ensureTask = nil
        retryTask?.cancel()
        retryTask = nil
        startedOrigin = nil
        startedUID = nil
        pendingForceIssue = false
        runtime.stop()
    }

    private var originString: String? {
        let raw = ServerOrigin.canonical(for: auth.server) ?? auth.server.absoluteString
        let trimmed = raw.hasSuffix("/") ? String(raw.dropLast()) : raw
        return trimmed.isEmpty ? nil : trimmed
    }

    private func readyToRun() -> Bool {
        auth.isReady && auth.state.signedIn && auth.state.user?.id != nil && originString != nil
    }

    private func reconcile(forceIssue: Bool = false) {
        guard readyToRun(), let uid = auth.state.user?.id, let origin = originString else {
            stop()
            return
        }
        // origin 或 uid 已变化但 runtime 还在跑旧实例：先停掉。
        if runtime.isRunning, startedOrigin != origin || startedUID != uid {
            stop()
        }
        pendingForceIssue = pendingForceIssue || forceIssue
        if !pendingForceIssue, runtime.isRunning, startedOrigin == origin, startedUID == uid {
            return
        }
        // 同一身份已有在途 ensure 则不重复发起。
        if ensureTask != nil { return }

        let expectedServer = auth.server
        ensureTask = Task { @MainActor [weak self] in
            guard let self else { return }
            defer { self.ensureTask = nil }
            do {
                let info = try await self.ensureClient.ensure(
                    server: expectedServer, uid: uid, forceIssue: self.pendingForceIssue,
                    accessTokenProvider: { [weak auth = self.auth] in
                        guard let auth else { throw AuthError.notSignedIn }
                        return try await auth.accessToken()
                    }
                )
                guard !Task.isCancelled, self.readyToRun(),
                      self.auth.server == expectedServer,
                      self.auth.state.user?.id == uid else { return }

                self.onHostIDResolved?(info.hostID)
                self.runtime.start(config: self.makeStartConfig(origin: origin, credential: info.composite))
                self.startedOrigin = origin
                self.startedUID = uid
                self.pendingForceIssue = false
                self.failureCount = 0
                self.nextRetryAt = .distantPast
            } catch is CancellationError {
                return
            } catch {
                guard self.readyToRun(), self.auth.server == expectedServer,
                      self.auth.state.user?.id == uid else { return }
                self.failureCount += 1
                let delaySec: Double = min(60, pow(2.0, Double(min(self.failureCount, 4))) * 5)
                self.nextRetryAt = Date().addingTimeInterval(delaySec)
                AicLog.debug("mobile host ensure failed (\(self.failureCount)): \(error.localizedDescription); retry in \(Int(delaySec))s")
                self.retryTask?.cancel()
                self.retryTask = Task { @MainActor [weak self] in
                    try? await Task.sleep(nanoseconds: UInt64(delaySec * 1_000_000_000))
                    guard !Task.isCancelled, let self, Date() >= self.nextRetryAt else { return }
                    self.reconcile()
                }
            }
        }
    }

    private func handleRuntimeStatus(_ status: [String: Any]) {
        guard let state = status["state"] as? String, state == "error" else { return }
        guard status["credential_invalid"] as? Bool == true else { return }
        guard !pendingForceIssue, Date() >= nextRetryAt else { return }
        // Reset/到期后不能继续复用本地死 Credential；强制 Issue 同一 Host 获取新 JWT/secret。
        // pendingForceIssue 会贯穿后续 ensure 网络失败与退避，直到新运行时成功启动。
        nextRetryAt = Date().addingTimeInterval(5)
        reconcile(forceIssue: true)
    }

    private func handleForeground() {
        if runtime.isRunning {
            runtime.tickNow()
        }
        guard readyToRun() else { return }
        if !runtime.isRunning, ensureTask == nil {
            // 回前台补一次失败重试（若已有退避定时器未到期，这里也只重试一次）。
            retryTask?.cancel()
            retryTask = nil
            nextRetryAt = .distantPast
            reconcile()
        }
    }

    private func makeStartConfig(origin: String, credential: String) -> [String: Any] {
        let info = Bundle.main.infoDictionary
        let shortVersion = info?["CFBundleShortVersionString"] as? String ?? "0.1.0"
        let arch: String = {
            #if arch(arm64)
            return "arm64"
            #else
            return "x86_64"
            #endif
        }()
        return [
            "serverOrigin": origin,
            "credential": credential,
            "deviceType": "ios",
            "deviceName": InstallIdentity.deviceName,
            "hostname": ProcessInfo.processInfo.hostName,
            "version": MobileHostEnvelope.versionWithVPrefix(shortVersion),
            "numCpu": ProcessInfo.processInfo.processorCount,
            "arch": arch,
        ]
    }
}
