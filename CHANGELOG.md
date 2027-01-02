# Changelog

本仓库 0.x 阶段遵循 SemVer：破坏性变更进位 minor。
发版改 `core/cfg/config.go` 的 `Version`（带 `v` 前缀）并在本文新增版本节；
构建产物版本统一从 `git describe` 注入，桌面使用 `mygo build -version`。
更早版本见 GitHub Releases。

## v0.15.0（2027-01-02）

- **0.x 破坏性变更进位 minor `v0.15.0`**：退役原生 `pageStorage`/`aicHost.fs` 与保活窗/`web_host` worker，改原生 host 单连接统一订阅执行与通知桥，调整 `Client.CallHost` 与桥订阅 `owner` 契约（`aic/1`、`aic_rtc/1` 标签不变但线格式/签名 preimage 与桥接口需同批升级；Desktop/iOS/鸿蒙须重新构建安装，ESP32 须刷固件，与新版 `aic` 配套上线）。
- **移动端原生壳版本升 `0.2.0` 与版本来源修正（2027-01-02）**：iOS `MARKETING_VERSION` → `0.2.0`、`CURRENT_PROJECT_VERSION` → `2`（IvecAI/Watch 四个 XCBuildConfiguration 与 `gen-project.py` 默认参数同步），修复两份 `Info.plist` 写死 `0.1.0`/`1` 覆盖构建设置的问题（改用 `$(MARKETING_VERSION)`/`$(CURRENT_PROJECT_VERSION)`，使 `app_info` 与移动 JS Host 上报的 `client_version` 跟随新版本）；鸿蒙 `app.json5` 升 `versionName: "0.2.0"`、`versionCode: 1000003`，`AicHostBridge` `app_info` 不再硬编码 `'0.1.0'`/`'1000000'` 而改读 `bundleManager` 真实包信息；Android 早期壳同步 `0.2.0`/`versionCode=2`；同步修复本版未推送代码遗留的鸿蒙 ArkTS 编译阻断（此前未跑 `assembleHap` 未发现）：`AicHostBridge` `pushEvent` 的无类型 `?? {}` 改 `new Object()`、`invoke` 的 `ctx` 参数与 `MobileHostProtocol.buildWorkspaceUIInvokeScript` 的 `ctx` 参数改为 `Object`，`MobileHostController` `ui_script` 局部 `Record` 字面量改 `UiScriptContext` class 实例，消除 `arkts-no-untyped-obj-literals`（本地 `build.sh debug` / `assembleHap` 已实测 `BUILD SUCCESSFUL`，HAP `module.json` 实测 `0.2.0`/`1000003`，`tests/*.mjs` 27/27 通过）。**生效需重新构建 iOS / 鸿蒙 App。** 切换口径：协议标签保持 `"aic/1"` 不做旧客户端兼容，部署后端前须把全部运行中 Pod/Desktop/移动包同批替换为本版（含 Linux CLI 节点）并刷 ESP32 固件、强刷 Web。
- **发版前审查加固（2027-01-02）**：① `memQuotaFS` 单锁串行化以底层真实 Stat 结算增量，`used` 恒等于目录项记账之和，修复多句柄覆写/O_TRUNC 后旧句柄写导致的误拒与配额穿透（硬链按目录项保守计费）。② `NetClient` 非 `AllowPrivate` 路径所有解析 IP 先过 SSRF 校验，再按最多 4 并发滑动窗口竞速（单 IP 5s、整体预算 15s，首成功即取消其余并回收迟到连接），避免首 IP 黑洞卡满请求超时。③ `hostStreamSend` 背压超时/发送失败与超 64KiB 分支统一 `handle.close()` 摘除流句柄并返回带 `error` 的失败结果，杜绝流存活期间静默挖空字节块。④ `BridgeSub`（Go）与移动 JS `bridgeSub` 在 Flush 失败时按 token 回滚 map 项并物理 `Unsubscribe`，不留页面认为失败的幽灵订阅；两份 `mobile-host.html` 已重新构建同步。
- **执行层网络与内存边界加固（NetClient / UFS 内存层）**：① `NetClient` 私网阻断补齐 RFC 6598 CGNAT `100.64.0.0/10`（Tailscale/Headscale 常用段）并对 4-in-6 地址先 `Unmap` 再判；连接阶段 `DialContext` 改为自行解析、逐个校验全部目标 IP 后直接对已验证 IP 字面量拨号，消除 `checkTarget` 与 `Dialer` 二次解析之间的 DNS rebinding 窗口。② `UFSAdapter` 的 `MemPrefixes` 内存层（cloud `/dev`/`/proc`）统一包入 `memQuotaFS`（默认上限 `DefaultMemMaxBytes = 256 MiB`，可经 `UFSAdapterConfig.MemMaxBytes` 调整）：写入前预检、超配额返回 `ENOSPC` 不分配内存，原地覆盖不重复计费，Remove/Truncate 释放额度，Rename 只改键；跨内存层/跨执行共享同一池。③ `ufsAdapter.MkdirAll` 幂等短路限定在 jail 内，不再对界外路径做未过门预 `Stat`。回归：`exec/execution` 全部测试 + `-race` + Win/Linux 交叉编译。

- **原生 host 统一订阅执行与通知，三端网页层零 NATS 连接**：新增 host 通知桥接口 `host_sub`/`host_unsub`/`host_pub`/`host_status`（subject 强制拼 host 自身 `uid` 前缀，后缀白名单与 host JWT ACL 对齐：sub 只放行 `s.`/`aigc.` 与自身精确 `hdn.{host_id}.rtc.in` 且禁 `>` 多级通配，pub 只放行 `hdn.{id}.rtc.in` 信令，不提供 `host_request`/`BridgeRequest`/`sub_resp`——JWT `Pub.Allow` 内无 request 应答服务且页面零调用方）。桥订阅带 `owner` 页面代次参数：新 owner 首次 `BridgeSub` 原子接管并退订上一代残留订阅，`BridgeUnsub` 忽略 owner 不匹配的旧代次迟到退订；`BridgeSub`/`bridgeSub` 完成 `FlushTimeout`/`flush` 后才返回成功，回调比对物理订阅 token 丢弃旧句柄迟到消息；native 桥入口在 `host_sub`/`host_unsub` 上透传 `owner`。Desktop Go host（`exec/host/bridge_channel.go`）在 `c.nc`（与 `tools.req` 同一条连接）上执行订阅，消息经 `BridgeEventSink` → MyGo `host.notify` 事件 → `bridge.js` → `window.aicHost` 推给页面，连接关闭/替换自动清理与重挂桥订阅句柄，重连/断开发送 state 事件；移动 host runtime（`host-client.js` + `browser-entry.js`）在自身 `nc` 上实现同名桥方法与重连重挂，事件经 `bridge.invoke('host_bridge_event')` 推给原生壳，调用结果经 `host_bridge_result` 回调原生并结算工作区 `aicHost.call` Promise。鸿蒙 `AicHostBridge`（新增 `WorkspaceHostBridge`）与 `MobileHostController`、iOS `AppCoordinator` 与 `MobileHostRuntime` 完成工作区 `host_*` 请求转发与 `host.notify` 事件下发（iOS `stop()`/鸿蒙 `stop()` 均失败收尾在途调用）。两份内嵌 `mobile-host.html` 已重新构建同步，新增 Go/JS 单测；Desktop 同步删除 `ensureKeepalive`/`closeKeepalive`/`keepaliveWin` 保活窗代码与对 `/worker-keep.html` 的引用（配合同轮 `aic` 前端：`nc` 在原生壳只是经 `$client` 桥调上述接口的门面，不再建立任何 NATS 连接或加载 `web_host.js`）。**生效需重新构建 Desktop 与 iOS/鸿蒙 App，并配合新版 `aic` 前端。**

- **Desktop 退役 SharedWorker 保活窗**：删除 `gui/login.go` 的 `ensureKeepalive`/`closeKeepalive`/`keepaliveWin` 及 `gui/window.go` 的 `keepalive` 标记与全部调用点，`restartWorkspace` 不再重建保活窗。原生 host 的 `tools.req`/RTC/presence/exec/fs 本就由 aic-pod 原生进程持有，工作区 WebView 的 `window.aicHost.ui.tabs`/`exec` 在新版 `aic` 前端中原地本地执行（不再绕 `web_host.js` worker），页面通知改由原生 host 经下条 host 通知桥推给 `$client`（网页不再建立任何 NATS 连接），隐藏窗 `/worker-keep.html` 不再被引用（对应 `aic` 仓已删除该文件）。**生效需重新构建 Desktop（并配合含本轮前端改动的 `aic` 平台）。**

- **Review 收敛修复：移动 typed fs、流关闭竞态、RTC 连接池与换钥、Desktop 会话对账与 UI 桥身份（无版本 bump，协议标签不变）**：① 移动 `TypedFS` `#readRange` 按原生单次 256KiB 上限循环偏移读满，`write`/`copy`/hash 条件不再静默截断前 256KiB；`FSCondition` 严格对齐 Go（`absent`/`hash`/`any` 恰一，`move` 禁 `hash` 且先验源存在（源不存在不碰 dst），`{any:true}` 覆盖限同类（文件→文件或目录→空目录，目录走非递归 `fs_remove` 使非空目录安全失败，绝不先递归删光目标；跨类型覆盖直接拒绝），目录拷贝要求 absent 目标，拒绝拷入自身/子树与根目标），`roots()` 不再谎报 `atomic_replace: true`。② `gui/host_tools.go` 流句柄 `close` 只取消 ctx 不关 `input`，发送侧 select `ctx.Done()` 并带 2s 背压上限（`hostStreamSendTimeout`，缓冲满且消费端停滞时有界返回 false 而非无限挂到 30 分钟流超时），消除 send-on-closed-channel panic；`hostToolExec`/`hostFSCall` 的 `timeoutMS` 统一封顶 30min。③ Desktop `reconcileSession` 只凭 `vb_refresh` 缺失判登出（`vb_access` 短暂空窗保留 host 与缓存 session），`pushHostIDToPage` 只更新 `host_id` 不动 `uiBridge`；补回三方登录回跳在 link goroutine 内 `enterWorkspace` 收尾关登录窗并拉起工作区（保活窗在本版后续条目中退役）；`gui/permissions.go` 非 macOS 不再单独渲染 macOS 权限提示组。④ 出站 RTC 连接缓存按 `(targetHostID, sessionID, agentID)` 分键并加 in-flight 合并，修复跨 session/agent 串租约与并发冷启动互关连接；NATS `ReconnectHandler` 异步 `startRTC` 刷新平台票据公钥；`SessionAuth.Bearer` 为 nil 时正确回落 `NatsToken`。⑤ 移动端 `ui` 桥全链路（QuickJS `sandbox.js` → 原生 `ui_script` → 工作区 `u.exec`）透传 `userId/sessionId/agentId` 第 3 参；鸿蒙 `host_id` 不再持久化预填，stop/登出时清空 `WorkspaceUI.hostID` 并同步清空页面 `window.aicHost.host_id`。两份内嵌 `mobile-host.html` 已重新 build 同步。**生效需重新构建 Desktop 与 iOS/鸿蒙 App。**

- **去 pageStorage 原生存储桥、typed fs 与 RTC 安全收敛（本轮 review，未发布节收敛，协议标签保持 `aic/1` 与 `aic_rtc/1`）**：① 退役原生 `pageStorage` 与 `window.aicHost.fs`：删除 `gui/pagefs.go`（及测试）、iOS `PageStorage.swift`（及测试与 pbxproj 引用）、`gui/bridge.go` 的 `Host.FS`/`pageStorage` cap 与 `bridge.js` 的 `aicHost.fs`；原生选文件 `filesPick` 直接用 `getHostID()` 构造路径（修复静态 key 下误报未绑定），`filesSave` 对 `/fs/cloud` 走带凭证 HTTP 下载、其余走调用方字节，绝不 GET `/fs/{host_id}` HTML 壳。② `Client.CallHost(ctx, targetHostID, req)` 去掉 `grantApproved` 参数与 `"local-ui"` 伪 session，`exec/host/host_stream.go` 本地直调同步；修复 `GetTicket` 在首连发空串 `connection_id` 导致 `/direct-tickets` 400（抽出 `directTicketBody` 省略空字段并补单测）；`gui/host_tools.go` `hostExecParams` 去掉 `NoSandbox`，新增 `host_fs_call` 走 typed `fs` 供 `$hosts` 前端原生桥调用。③ 移动端 JS Host 新增 `src/fs-typed.js`（`TypedFS`，与 `hostfs` 对齐的 typed 方法与有界字节源引用），`scope="fs"` 信封拒绝非 `fs` action，两份内嵌 `mobile-host.html` 已重新 build 同步。④ 协议版本保持 `ConnectProtocolVersion = "aic/1"` 不变（`agent_id` 作为 `aic/1` 信封 `omitempty` 字段传递）。**生效需重新构建 Desktop 与 iOS App；与新版 `aic` 同批部署。**

- **`agent_id` 签名信封与三端 canonical 向量、RTC 换钥与出站缓存治理（破坏性，无兼容层；协议标签保持 `aic/1`）**：① `NatsRequest` 新增 `agent_id`（`json:"agent_id,omitempty"`）进入 HMAC 签名 preimage，非空须 `ValidID`；`ConnectProtocolVersion` 保持 `"aic/1"`、`ToolProtocol` 同为 `"aic/1"`，所有 HMAC 验签端（Go Pod、移动 JS、ESP32 C）同步纳入该字段的 canonical 编码。② ESP32 `aic_protocol.c` 白名单与 `aic_nats_preimage_from_root` 补齐 `agent_id`（位于 `origin` 与 `scope` 之间，与 Go struct 序一致），签名向量扩展至 7 条并新增 `agent_id_exec`（Go 生成 `testdata_vectors.h`、C 测试对全部 `expect_ok` 向量做 preimage 逐字节比对、JS `protocol.test.js` 用同一固定向量验签/重签/篡改测试），消除多端手写 canonical 漏字段无向量兜底的问题。③ `agent_id` 全链路注入：`execScript` 设 `AIC_AGENTID` 与 `ExecRequest.AgentID`（ctx `AgentFromContext`），移动 JS Host `protocol.js` 允许并透传 `agent_id` 到 QuickJS `AIC_AGENTID`（两端 `mobile-host.html` 已重新 build 同步）；`ui` 根命令 `UICommandRequest` 携带 `UserID`（来自 `OwnerFromContext`）/`SessionID`/`AgentID` 到 `workspaceUICommandHandler`；`RtcTicket` 增 `agent_id`、`peerLease`/`toolCaller`/`Disconnect` 携带 `AgentID`，`CallHost` 本地直调也补 `Caller.AgentID`，打通 host↔host RTC 与 UI 桥的 `AIC_AGENTID`（外层 `aic` 的 `/direct-tickets` 同步接收 `agent_id`）。④ RTC 公钥轮换与连接池修复：`startRTC` 记录 `rtcEpoch` 在锁外拉公钥后校验代次（`stopRTC` 递增代次），杜绝 `Close`/`stopRTC` 后迟到写回复活 `rtcSvc`；拆出 `ensureRTC()` 供外呼复用现有 svc，不再每次 `getOrOpenRemoteConn` 缓存未命中都同步 HTTP 拉公钥；出站缓存改为 `map[string]remoteToolConn{svc, conn}`，复用前校验所属 `svc` 未变且 `ToolConn.Closed()` 为 false，换钥/`stopRTC` 清理对应缓存，`CallHost` 请求失败按 conn 指针身份 `evictRemoteConn` 淘汰，修复换钥后旧 svc 缓存连接永久 `Connection closed`。⑤ `hosts_nats_test.go` 补 `AgentID` 篡改必拒用例；`ui_commands_test.go` 补真实 `Engine.Exec` 下 `ui` 命令三身份测试，`rtc_pubkey_test.go` 补并发 `stopRTC` 不复活与缓存精确淘汰测试。文档与 AGENTS/README 同步。**生效条件：与新版 `aic` 后端同批升级全部客户端（Go Pod/Desktop 重新构建、iOS/鸿蒙 App 重打包含新 `mobile-host.html`、ESP32 刷固件、`web_` 浏览器强刷新版前端），所有验签端须同批升级以识别 `agent_id` preimage 字段。**

- **Desktop 修复 Windows 上 `Alt+Space` 弹系统菜单且 `Alt+Space`/`Alt+F` 等 OS 快捷键失效**：WebView2 在原生加速器层吃掉 `Alt` 组合键，页面 DOM `keydown` 收不到；同时 MyGo 无边框窗口保留 `WS_SYSMENU` 并放行 `WM_SYSCOMMAND(SC_KEYMENU, ' ')`，弹出系统菜单。`gui` 在 Windows 无边框主窗口上挂载非 `Hidden` 菜单项组成的加速键表（窗口 `barless()` 不画菜单栏），借 MyGo 现成的 `AcceleratorKeyPressed` 在原生加速器层截住组合键并设 `Handled`（不调阻塞 `Eval`），Go `Click` 经 MyGo 事件 `desktop.nativekey` 推给 `bridge.js` 派发 `KeyboardEvent`，由 `os.html` 现有 keymap 执行动作；`bridge.js` 初始与 `aic:keymap-changed`/`storage` 变化时经 `Desktop.Shortcuts("set", km)` 同步自定义 keymap 重建加速键表。主窗口 `WM_SYSCOMMAND` 子类化吞掉全部 `SC_KEYMENU`（含 `Alt` 单按与未绑定 `Alt+字母`），防止 `w.hmenu != 0` 时弹出隐藏菜单栏浮层，窗口销毁自动还原。**需重新构建并重启 Desktop 后生效。**

- **iOS / 鸿蒙 / ESP32 对齐统一 host 模型**：① `Caps` 新增 `exec_lang="cmd"`（`ExecLangCmd`，`EffectiveExecLang` 支持）与 `ui_bridge` 字段；Go Pod `buildCaps` 按是否有 `UICommandHandler` 上报 `ui_bridge`。② ESP32 `build_caps` 上报 `exec_lang: "cmd"`（单命令行分发，`commands` 发现、禁管道，无 `fs` 无 UI 桥）；平台 `host_list` 同步修正 `fs.actions: []` 误显示 `fs` 的问题。③ iOS / 鸿蒙移动 JS Host 上报 `ui_bridge: true`，`exec[js]` QuickJS 沙箱新增全局 `tabs(tab_id?)` 与 `ui(tab_id, script)`（`commands()` 同步列出，桥原生方法 `ui_tabs`/`ui_script` 统一返回 `{value_json}`）；两端工作区 `window.aicHost` 注入 `uiBridge: true` 与 `host_id`（不另注册 `web_` 临时 host），原生 `ui` 指令经各自原生桥送到工作区 WebView 的 `__aicHostUI` / `__aicHostTabs` 执行（iOS 走 `evaluateJavaScript`，鸿蒙走 `WorkspaceUI` + 既有 `aicHostNative` 的 `mobile_ui_result` 回调）。④ vsh `tabs` 根命令支持 `--tab_id N` 只返回指定 tab 窗口列表。**生效需重新构建安装 iOS / 鸿蒙 App（含新内嵌 `mobile-host.html`）并重刷 ESP32 固件；须配合支持 `/api/link` 与 `cmd`/`ui_bridge` 的新后端。**

- **Host 统一协议与 `aic_rtc/1` 数据通道、会话票据接入（破坏性，无兼容层，`ConnectProtocolVersion` 保持 `"aic/1"`）**：① `core/protocol`：NATS 主题改上行 `u.{uid}.hup.{host_id}.caps|presence`（去 `cred_ver`）与下行 `u.{uid}.hdn.{host_id}.tools.req`、RTC 信令 `u.{uid}.hdn.{host_id}.rtc.in`（`RtcSignal` 加 `From`/`To`，删除 `HostInboxSubject`/`RtcOutSubject`/`NatsSubject`/`HostIDPrefix` 及 inbox 通配）；新增 `NatsVerifyUnsigned`（拒绝非空签名，其余目标/窗口/协议校验同 `NatsVerify`）；WebRTC 工具通道常量改为 `RtcChannel = "aic_rtc/1"` 与 `RtcToolProtocol = "aic_rtc/1"`（`caps.mgmt.transports.rtc.protocol` 同步上报 `"aic_rtc/1"`，`proxy` 仍为 `"aic/1"`）；`RtcTicket` 改平台 Ed25519 签名/验签（域 `aic/host/direct-ticket/v2`，增 `CallerHostID`，删除 `RtcDirectKey` 与凭证代次绑定），`caps.go` 新增 `ExecLangWebJS = "webjs"` 三方言。② `exec/rtc`：`Config` 改用平台 `TicketPublicKey`（离线验票），对称信令发对端 `rtc.in`；新增 `dial.go` 主动外呼 `Service.OpenTools` 与可复用 `ToolConn`（`Request`/`Renew`/`Close`，自带二进制分块重组与续租）。③ `exec/host`：客户端精确 `QueueSubscribe(tools.req, hostID)` + 精确订阅 `rtc.in`，上行改 `hup`；`identity.go` 支持静态 Key 与 `SessionAuth`（NatsToken/Bearer 回调）双模式，会话票据模式 `allowUnsigned`（禁中继）且无静态 Key 可启动（`runtime.go` 增 `SetSessionAuthProvider` 等，`exec/pod` 会话 provider 存在时清 `o.Key`）；新增 `ui_commands.go` 注册 vsh 根命令 `tabs`（查 tab）与 `ui`（`ui --tab_id N --script '...'` UI JS 执行器，无子命令白名单，转发 `UICommandHandler`）与统一异步入口 `Client.CallHost`（本机直调，远端走 `aic_rtc/1` 自动取票）。④ `core/creds` 增 `EnsureHostOnly`（仅确保常驻 host，不新增 `connect-ticket` 换票接口），平台接入端点前缀由 `/api/nc` 整体更名 `/api/link`（含 `/api/link/ensure`、`/api/link/issue`、`/api/link/protocol` 与 NATS WS `/api/link`，所有客户端同步切换）。⑤ Desktop `gui`：登录态不再 Issue 本机静态 Key，改为 `EnsureHostOnly` 取常驻 `host_id` + 原生 `vb_access` access JWT 直连作 NATS 凭证（登出清 provider 停 host），注册 `workspaceUICommandHandler` 在工作区 WebView 调用统一页面桥 `window.__aicHostTabs` / `window.__aicHostUI`（底层经 SharedWorker `web_host.js` 统一路由），`window.aicHost` 新增 `host_id` 与 `capabilities.uiBridge: true`。⑥ 移动端 JS Host（`mobile/host-runtime`）切到精确 `hdn...tools.req` 订阅、`hup` caps/presence，验签对齐新 subject 与免 HMAC 分支，已重新构建并同步 iOS/鸿蒙内嵌 HTML；ESP32 `aic_client`/`aic_core` 切到 `hup`/`hdn` 新主题并更新签名向量（C 测试与 ASan/UBSan 通过）。`docs/reference/{hosts-tools.md,client-bridge.md,mobile-host.md}`、`docs/architecture/overview.md` 同步更新。**生效需与 `aic` 后端同批升级所有客户端（旧 `h.*`/`aic-tools` 信封与新平台互不兼容），Desktop 需重新构建，移动 App 需重装，ESP32 需刷固件。**

- **设置页新增系统权限自检与申请分组（Desktop macOS / iOS / 鸿蒙）**：Desktop 在「运行」后新增「系统权限」（仅 macOS），复用 MyGo `permissionflow`（purego，不依赖 cgo）检查/申请辅助功能、屏幕录制与麦克风，窗口重新激活时自动刷新，并附 ⌘Q 重启提示；iOS 设置新增麦克风、蓝牙（只读 `CBManager.authorization`）、日历（只认 `fullAccess`）检查，未决定权限进页顺序申请一次，拒绝后「去设置」；鸿蒙 `module.json5` 补 `ohos.permission.MICROPHONE`（normal / user_grant，含 reason 与 inuse 场景）与 `string.json` 理由文案，设置新增麦克风与日历权限行，工作区 ArkWeb 新增 `onPermissionRequest`——仅对受信任平台 origin 放行 `TYPE_AUDIO_CAPTURE`（先确保 App 级麦克风权限已授予），其余资源或非本站 origin 一律 `deny()`。三端文案统一加在 `client-bridge/l10n.json` 并同步鸿蒙 `rawfile/l10n.json`。**需重新构建 Desktop、重装 iOS / 鸿蒙后生效；鸿蒙上架隐私问卷需补勾麦克风权限用途；手机端权限弹窗与鸿蒙设置跳转 Want 仍需真机验收。**

- **host 虚拟 `curl` 对 `/fs/cloud/` 自动注入设备 Bearer**：host `NetClient` 的平台身份注入前缀在共享默认 `/skills/cloud/` 之外追加 `/fs/cloud/`（不改 cloud 默认注入面），同 origin 的 `/fs/cloud/u/{uid}/...` 可直接 `curl` 下载/上传而无需手动带凭证；`pull`/`push` 保留（目录递归、与 page 同名同参契约、包安装底层 `cloudFS` 复用）。

- **ESP 待机界面去冗余文案与语音重连修复（2026-12-30）**：① 名字下方合并为**同一槽位文字/按钮互斥**（中心 y=266，`refresh_talk_slot` 在每次 `render_subtitle` 与对话开关状态变化时刷新）：有状态/字幕文字只显示文字并隐藏按钮，无文字只显示「开始对话/结束对话」按钮（删全部「点下方按钮开始对话」，在线待机不再常驻「请说话」而直接显示「结束对话」）；字幕文字支持轻点结束对话（位移 <25px 防误滑）。字幕为**单行跟随模式**（`LV_LABEL_LONG_MODE_CLIP` 高 22，`render_subtitle` 用 `lv_text_get_size` 按 228px 像素宽度只保留最新尾部，旧字滚出不截断新内容）。同时删除头像文字占位 `s_avatar_ph`（不再出现双「伊可」）。② 关闭 `CONFIG_MBEDTLS_HARDWARE_AES` 改用软件 AES：硬件 GCM DMA 每次加解密都申请 `MALLOC_CAP_DMA` 描述符缓冲，在内部 SRAM/DMA 堆被 WiFi、BLE、LVGL 内部缓冲挤压时（`dma_max` 仅 ~1.3–2KB）反复触发 `esp-aes: Failed to allocate memory`，导致 `POST /api/ai/realtime` 写失败与语音 WSS 握手 `ESP_ERR_MBEDTLS_SSL_WRITE/READ_FAILED` 循环重连（头像 HTTPS 同样失败）；软件 AES 不走 GDMA 且 240MHz 下速度相当，真机连 `https://ivec-ai.com` 实测一次建会话/握手成功并稳定 `ONLINE`。另在 `aic_realtime` 进入重连态时补打内部/DMA 堆剩余与最大连续块日志。**需刷入新 ESP 固件后生效。**

## v0.14.1（2026-12-29）

- **修复 Windows/Linux Desktop tagged 测试地址格式假设并保护手动试跑不建 Release**：`v0.14.0` tag CI 的 `desktop (mygo-windows-amd64)` 与 `desktop (mygo-linux-amd64)` 在第 12 步 `go test -tags=aic_desktop ./core/cuares ./core/nearby ./gui` 失败（`TestBLEOpenResetsOnlyWithoutLiveChannels` 与 `TestBLEOpenZeroDeviceExplainsStalePairingRecovery`），导致 GitHub Release job 未执行（`v0.14.0` tag 保留不改写，正式 Release 由本版本产出）。根因：测试把 `DiscoveryID` 硬编码为 macOS UUID 格式，而 tinygo 在 Windows/Linux 的 `bluetooth.Address` 是 MAC 地址（`ParseMAC` 只接受冒号分隔数字/大写十六进制），UUID 被解析成零 MAC 后在 `Open` 入口报 `invalid nearby BLE discovery_id`，未走到被测的连接/reset 分支。现改为 `testBLEDiscoveryID()` 按平台给出合法格式（macOS UUID / 非 mac `"02:11:33:44:55:66"`），并在本机 macOS、Linux amd64 容器实跑测试二进制验证通过。另修 `.github/workflows/build.yml` `release` job 条件补 `startsWith(github.ref, 'refs/tags/')`，使非 tag 的 `workflow_dispatch` 分支试跑只跑测试与构建、不触发建 Release。

## v0.14.0（2026-12-29）

- **工具信封协议标签统一为 `ToolProtocol` 并废除 `hosts_nats/3`/`hosts_rtc/3`（breaking）**：新增统一 `protocol.ToolProtocol`（取 `ConnectProtocolVersion` 主版本族 `"aic/" + major`，当前 `"aic/1"`；JS `TOOL_PROTOCOL`、C `AIC_PROTOCOL_NAME`），NATS 内层 `Request.protocol` 与 `Response.protocol`、RTC `aic-tools` 工具帧、HTTP `/api/hosts/{id}/proxy`、Web UI 与 `browser` 包 UI 的 RTC caps 判断全部同源；`caps.tool_protocols` 收敛为单元素 `["aic/1"]`，`caps.mgmt.transports` 用 map key（`proxy`/`rtc`）区分传输。NATS 签名 HMAC 域前缀同步改为 `ToolProtocol + "\n"`（当前 `"aic/1\n"`）。删除旧常量 `NatsProtocol`/`RtcProtocol` 与字符串 `"hosts_nats/3"`/`"hosts_rtc/3"`，无兼容层。**破坏性：后端上线后旧客户端、旧缓存 Web 页面会因 protocol/签名不匹配失败；RTC DataChannel 通道名 `aic-tools` 不变，工具 HMAC 在当前主版本族 `aic/1` 内稳定。**
- **接入协议版本改完整版本标签 + 数值 `client >= min` 门禁与升级发现端点（breaking）**：`ConnectProtocolVersion` 直接存完整标签 `"aic/1"`（JS `CONNECT_PROTOCOL_VERSION`、C `AIC_CONNECT_PROTOCOL_VERSION` 同值），未来抬最低要求写 `"aic/1.1"`。客户端 CONNECT `name` 线上格式为 `aic/<数字版本段>/<instance>`（当前 `aic/1/<instance>`），`ParseConnectProtocolVersion` 返回完整标签；比较函数与 `ProtocolVersionAtLeast` 入参均为带 `aic/` 前缀标签并逐数字段数值比较（`aic/1 < aic/1.1`、`aic/1.10 > aic/1.2`）。服务端 `natsauth` 在查库前拒掉 `< min` 客户端（如 `min="aic/1.1"` 时 `aic/1` 拒、`aic/1.1`/`aic/1.2` 放），错误带固定标识 `protocol_upgrade_required`；`client_version` 纯展示、`MinPodVersion` 与 `agent_version` 删除。新增公开免登录 `GET /api/nc/protocol`（`vigo.SkipBefore`、`Cache-Control: no-store`），返回 `{"min_protocol_version":"aic/1"}` 完整标签——解决 NATS broker 把自定义拒因抹成 `Authorization Violation` 的问题。**客户端确认过旧行为**：Go Pod 写 `state.json` `last_error` 并置内存 `protocolBlocked` 停连（重启进程解除）；移动 JS Host 置 `upgrade_required:true` 停连并发 `state:"error"` 状态（重新 `start()` 解除；原生壳当前存状态/回调未弹专门升级弹窗）；ESP32 进入 `AIC_CLIENT_UPGRADE_REQUIRED` 做 60s 低频重探。标签非法或探测接口不可达时回落普通鉴权重试，不误判升级。
- **近场 BLE 外层配置协议更名 `aic_nearby/1` 与 `relay` 外层/内层字段分离（breaking for near-field channel）**：`NearbyProtocol` 从 `"hosts_nearby/1"` 改为 `"aic_nearby/1"`（Go 常量、iOS `nearbyProtocolVersion`、ESP `AIC_NEARBY_PROTOCOL`），外层 `hello`/`apply` 响应协议一致性校验补齐。修复 `relay` 外层响应把 `protocol` 覆盖成工具协议值的同名歧义：外层请求/响应 `protocol` 恒为 `aic_nearby/1`，请求内层已签名包仍放 `nats_request`，响应的工具 `protocol.Response` 统一放在外层 `response` 字段（内层 `response.protocol` 仍为 `ToolProtocol`）；iOS 原生 `nearby_relay` 桥解包 `response` 后返回给 JS，JS 桥接口不变。仅影响近场外层格式，不改内层工具 HMAC 签名向量。**生效需重刷 ESP 固件、重装 iOS App 并重新构建 Desktop。**
- **CUA 内嵌驱动 `0.76.3 → 0.88.0` 与光标主题资产清理（breaking for cua 工具调用）**：`build/cua.json` 升至官方 `cua-driver-rs-v0.88.0` 并更新三平台 sha256；上游 `-binary` 包移除独立 `cua-cursor-theme(.exe)`，对应从 `keep`、`sync-cua.mjs` 注释和 `cuares_test.go` 断言中清除（Windows 仍保留 `cua-driver-uia.exe`，Linux 保留 `org.cua.WinRects` 所需的 `wayland-helper/`），许可证与第三方声明改为从固定 tag 拉取而非 `main` 分支。配套 `cua` 技能（`1.4.3`）直接使用 0.88.0 的 37 个 embedded 核心工具（`--legacy-mcp` 不启用），`cua_cast` MCP 输入回退同步改为 `hover`/`click`/`press_key` 新参数。**`go.mod` 已钉已发布 `aic-skills v0.4.19`（含 `browser` 1.2.19 `aic/1` 检查与 `cua` 1.4.3 0.88.0 手册）；需重新构建 Desktop 后生效**。
- **level 1 硬保护补齐全量分层配置路径（安全修复）**：修复 `hardProtectionPaths` 仍指向旧 `~/.aic/config.yaml`、漏掉现行 `global_config.yaml` 与 `servers/<key>/config.yaml` 的缺口；现按实际状态根（`cfg.StateDir()`，支持自定义 `AIC_STATE_DIR` 绝对路径）保护 `global_config.yaml`、`servers` 与 `servers/**` 及 browser 状态目录，普通 level 0 规则或会话 grant 不能覆盖写穿，所有者 `!!` 高层级规则仍可显式管理；`AIC_STATE_DIR` 非绝对路径时配置编译明确报错 fail-closed，不静默跳过保护。补自定义状态根回归测试。**需重新构建 Pod/Desktop 后生效。**
- **Android 壳默认工作区与文案复制路径修正**：`MainActivity` 默认工作区路径由旧 `/u` 统一为 `/`（对齐 iOS/鸿蒙与当前平台首页）；`app/build.gradle.kts` 的 `syncL10n` 源路径由错误的 `../client-bridge/l10n.json` 修正为仓根 `../../client-bridge/l10n.json`。**尚未在本机做 Android SDK/Gradle 构建验证，Android 壳整体仍处于未发布早期状态。**
- **跨平台测试编译修复**：`exec/host/command_preinstall_test.go` 的沙箱默认平台 map 改为逐项赋值，避免 `GOOS=windows` 下 `runtime.GOOS` 常量折叠与字面量 `"windows"` 键重复导致 `go vet` / 测试编译失败。**仅测试代码改动。**
- **统一文档架构收敛与签名上架口径对齐**：`docs/development/` 只保留 `todo.md`（移除已落地实施计划与 2 份废弃 in-process browser 基线 JSON）；`client-bridge`、`mobile`、`brand-assets` 迁入 `reference/` 并按当前代码重写/去历史包袱；`window.aicHost` 改为按四端真实 `capabilities`/方法列出契约；`cua-embedded` 并入 `guides/browser.md`（更新 cua-driver pin、`cua_sck` 原生采集与 `cua_cast:view`/`cua_cast:control` 流标签），macOS 签名公证、移动端签名备案与 App Store/AGC 上架合并进 `guides/release.md`；中英 README 同步补全四类客户端、分层配置真实 flag/env 键和协议升级前置说明。

- **exec 新增 `vhtml` 内建虚拟命令（2026-12-29）**：`NewRegistry` 核心可选命令由 3 个增至 4 个，新增 `exec/execution/vhtmlcmd` 直接 import `github.com/veypi/vhtml/toolkit`（go.mod 已升至 `vhtml v0.14.2`，预装技能包升至 `aic-skills v0.4.19`），以内嵌 goja 运行编译核提供模板静态检查（无需 Node 或本地 Go 工具链，文件读写走沙箱 `Invocation.FS`）；`exec/host` 可发现列表同步放行 `vhtml`，cloud 与设备共用同一 `NewRegistry()` 命令面一致。文档：`docs/reference/hosts-tools.md`。**需重新构建 Pod/Desktop 后生效。**
- **Windows 原生蓝牙添加显式配对、扫描收尾修复与陈旧配对自愈（2026-12-29）**：修复 Windows Desktop「蓝牙添加」报 `Bluetooth ATT error (code 0x0005)` 及扫描后立即配置报 `a scan is already in progress`。tinygo/bluetooth v0.17.0 的 WinRT 实现只建 GattSession、从不调用 `PairAsync`，外设 Security Request 不会像 CoreBluetooth 那样自动完成配对并挂起写入；且非打包桌面进程调默认 `PairAsync()` 在 Just Works `ConfirmOnly` 仪式下会立即返回 `Failed(19)`；其 `StopScan` 又是异步停止，原先 `Scan` 结果 channel 在底层 `adapter.Scan` 退出前就关闭，紧随的 `Open` 撞底层扫描未释放。`core/nearby` 在 Windows `Open` 连接后、GATT 发现/订阅前走 `Custom.PairAsync(ConfirmOnly)` 并在 `PairingRequested` 回调对 `ConfirmOnly` 执行 `Accept()`（`LockOSThread` MTA 线程执行，支持 context 取消与空指针防护），Exchange 遇 ATT `0x05`/`0x0F` 自动解绑重配一次并重发消息；`BLETransport.Scan` 改为等原生 `adapter.Scan` 返回后再关结果与释放锁。保持 `CGO_ENABLED=0`，macOS/Linux 路径不变，`go-ole`/`winrt-go` 转为直接引用。**需重新构建 Windows Desktop 后生效；实机已从解绑状态验证自动配对→`Open`→加密 `hello` 通过，桌面端完整 apply 流程待实测。**

- **ESP 对话入口改为头像下方专属按钮、取消全屏轻点开对话（2026-12-29）**：原先 `s_scr` 任意位置位移 <25px 的轻点都会发 `UI_ACT_TAP` 切换对话，导致横滑切头像、竖滑调音量稍不满 45px 阈值就误开对话。现在头像下方固定 `152×40`「开始对话/结束对话」胶囊按钮（待机蓝/对话中紫，`ui_set_conversation_active` 与 `g_conv_mode` 同步），只有点该按钮才切换对话（按钮按下同时唤醒背光）；背景轻点不再触发对话，横滑切 Agent、左半屏上下滑调音量、右半屏上下滑调亮度与长按 2s 关机保持不变。待机提示文案改为「点下方按钮开始对话」。**需刷入新 ESP 固件后生效。**

- **ESP Nearby NimBLE 绑定表溢出保护（2026-12-29）**：补上官方示例标准的 `ble_hs_cfg.store_status_cb = ble_store_util_status_rr`（原先未设置导致满表时 `ble_store_status` 返回 `BLE_HS_ENOTSUP` 直接拒绝新中心配对），`CONFIG_BT_NIMBLE_MAX_BONDS` 从 3 提至 8，避免多中心配对时过早顶满。**需刷入新 ESP 固件后生效；预防性加固，Windows 当前固件已可正常配对。**
- **移动端凭证自愈与 Nearby 通道所有权收敛（2026-12-29）**：共享 JS Host 将运行期连接失败统一纳入 error/retrying 退避，新增 typed `credential_invalid`；iOS/鸿蒙 forceIssue 在同一次恢复中保持到成功，鸿蒙不再立即热重启。Go 本地复用检查 JWT exp，Refresh 按 `exp-iat` 保留原 TTL。Go/iOS Nearby Configure 返回 DTO 不再携带 Credential，iOS 显式透传并统一使用 `server_origin`。iOS BLE 状态下沉到每个 channel；Desktop Scan/Open 统一协调，Close 可立即唤醒 Exchange，移除 Relay 30 秒硬超时和 Relay 锁内 Close。attached 尚无真实目标执行/重挂/删除同步，Configure 与 ready presence 暂停开放，direct 保持。补运行中断连、短 TTL、配置脱敏、通道竞争和 tagged BLE 回归；共享 mobile-host HTML 已重新生成。**需重新构建 Desktop、重装 iOS/鸿蒙；真机 BLE 仍需单独验收。**

- **ESP 空配置启动引导与旧配对恢复提示（2026-12-29）**：空 NVS 启动不再永久停留在“正在启动…”，立即显示“请打开 ivec.ai / 设备页添加并连接”；未配置点击不进入语音，只有 NATS 在线时才允许自动时钟页。ESP 在每次 BLE 连接成功后主动发起 Security Request，并对不降低安全等级的重复配对删除冲突旧 bond 后重试，修复新配对首次成功、后续重连却 `timeout on Write()` / 等 Notify 超时的问题。Darwin Nearby 对 GATT discovery 前的零值 Device 断连补充“重置/刷机后先在系统蓝牙设置中忘记旧配对再重试”的恢复提示；实机原始错误确认为 CoreBluetooth `Peer removed pairing information`。**生效需刷入新 ESP 固件；Desktop 错误提示需重新构建。**

- **Desktop 原生 BLE Nearby 与 ESP 广播修复（2026-12-28）**：`core/nearby` 新增统一 Go `tinygo.org/x/bluetooth` Transport，macOS/Windows/Linux 共用扫描、连接、MTU 分片、Notify 重组和 Relay；GUI 增加 `capabilities.nearby` 与 `aicHost.nearby.scan/configure/detach`，附属通道接入执行层 Relay/presence，切服/登出/退出关闭。仅 `aic_desktop` Darwin 构建开启 CGO/CoreBluetooth，纯 Go CLI 与 Windows/Linux Desktop 仍为 `CGO_ENABLED=0`，非桌面包明确 unsupported。ESP NimBLE 主广播改为 flags + Service UUID，完整名称移到 Scan Response，修复 32 字节超载；补全 NimBLE 单次初始化与纯 Notify Characteristic 的非 NULL access_cb；设备 UUID 改为 EFUSE MAC + 固定命名空间 SHA-256 派生 UUIDv8，清 NVS 后身份稳定且 factory 镜像可安全用于不同芯片。loopback `server_origin` 仅作为可编辑的私网 LAN 建议值，用户可覆盖内网域名/入口 IP；BLE host 使用外部 SPIRAM，并开启 NimBLE NVS 配对持久化，避免设备重启丢失绑定而中心端仍保留旧配对；NATS supervisor 与 Realtime 使用 PSRAM 任务栈、退出挂起后由父生命周期回收，执行 flash/NVS 的 NATS worker 保持内部栈；Realtime 队列/信号量使用静态 PSRAM，配置后的延时复用 housekeeping 重启，避免启用 BLE 后 NATS/Realtime 内存不足。**生效需重新构建 Desktop 并刷入新 ESP 固件；macOS Nearby/ESP 独立 Host/Realtime 已实机验证，Windows/Linux BLE 仍须分别验收。**
- **Host Ensure 与 Issue 分离、顶级独立 Key 与附属 presence 上报（2026-12-28）**：`/api/nc/ensure` 只接收 `{device_uuid,name,type,os,parent_host_id}` 并返回 `{host_id,host_ref,uid}`；顶级 Host 再调 `/api/nc/issue`（`{host_id,ttl_seconds}`，`ttl_seconds=0` 客户端默认 315360000 秒/10 年，不再走派生模式）获取稳定 `<host_id>.<四段>` Credential，重复 Issue 只续期不换 key/version/secret。Go `core/creds.Ensure`、Go `core/nearby`、iOS `MobileHostEnsureClient`、iOS Nearby 配置与 Harmony `MobileHostController` 均已切换；本地已有同 Host 的 Credential 日常不重复 Issue。独立 Watch/ESP 等直连设备各自 Key 与连接；只有无联网/无客户端能力的设备才 attached（只 Ensure）。本地复用增加 JWT `exp` 检查，平台 Reset/到期或鉴权失败时生命周期层强制 Issue 后重启，避免死凭证永久重连。父客户端 presence 增加 `attached: [{host_id,state,caps}]`（仅 Relay 表真实通道，无父 Credential，无 connection_id）。**生效需配套平台后端、重装 iOS/Harmony/Desktop App；ESP 固件未改。**
- **客户端近场发现统一 Ensure 交付与附属中继（`hosts_nearby/1`，2026-12-28）**：新增 `core/nearby` Transport/Channel/Service/HTTPPlatform/Relay，同一客户端通道完成扫描、`hello → /api/nc/ensure → apply` 与附属转发；平台不感知发现方式，进程内 Host 与 BLE Host 走统一发现通道（凭证后续已收敛为顶级 Ensure/Issue 独立 Key，见上方条目）。`hosts_nats/3` 增加 `relay_host_id` 并保留真实目标 `host_id`，Go Pod 无 NearbyRelay 时明确拒绝。iOS 新增 CoreBluetooth 与 `aicHost.nearby.scan/configure/detach`，移动 JS Host 支持原生中继；ESP32 新增 NimBLE 配网、分片重组、设备 UUID 持久化和直接设备凭证写回（ESP 附属执行仍 unsupported）。**生效需配套平台后端、重新安装 iOS App 并刷入新 ESP 固件；仅构建不代表真机 BLE 验收。**
- **修复 iOS 取消 Apple 登录误报红字与控制器提前释放**：`AppleSignInClient` 用 `activeController` 强引用持有 `ASAuthorizationController` 至回调结束（修复局部变量在弹窗期间被 ARC 提前释放导致流程以 `ASAuthorizationErrorUnknown 1000` 异常中断），重入先结束旧请求并忽略非当前控制器的迟到回调。新增纯逻辑 `AppleSignInErrorClassifier` 区分取消与失败（官方 1001 及底层错误链中的 1001 判为取消；裸 1000 不静默吞，仅打 `AicLog` 域码/底层码诊断并展示本地化友好文案 `error.apple_sign_in_failed`），`LoginView` 取消时保持 `errorMessage` 为空。回归脚本 `scripts/test-apple-signin.sh`。**生效需重新构建安装 iOS App。**
- **iOS / HarmonyOS 内嵌 JS Host 执行端（与 App 同进程同生命周期，`exec_lang="js"`）**：壳在登录 ready 后由原生 `POST /api/nc/ensure`（显式 Bearer + `Origin`）Ensure+Issue 独立设备凭证并存 Keychain / Asset Store（access token 不进 WebView），托管独立隐藏 WebView 运行共用的 `mobile/host-runtime` 单文件本地包（NATS `wsconnect` 走 `/api/nc`、WebCrypto HKDF/HMAC K_tool 验签与签名、caps v2 + 原生驱动的 15s presence tick、nonce 防重放）。`exec` 在内嵌 QuickJS WASM 沙箱中执行 async JS 脚本（内存/栈/超时中断与 cancel 取消，沙箱内无 DOM/fetch），暴露 `phone.info/battery` 与 EventKit / Calendar Kit 日程增删改查及 `commands()` 发现；`fs` 在受管沙盒文件根（防 `..`/symlink 逃逸、原子写）上实现 `Method="text"` 五动作，供 AI `fs` 工具直达。`caps` 新增可选 `exec_lang` 字段；原生桥方法共 15 项（设备/电池/对时 3、日程 5、文件 7）在两端 Swift/ArkTS 对齐实现，由原生 15s tick 防隐藏定时器节流；登出/切服/换号完整停止。契约见 `docs/reference/mobile-host.md`。**生效需重新安装 iOS / 鸿蒙 App（iOS / 鸿蒙需配套支持 `exec_lang` 的平台版本）。**

## v0.13.4（2026-12-27）

- **CUA 预装包升级原生采集、双向控制流与原生直投（依赖 `aic-skills v0.4.16`）**：`make skill-bin-<darwin-arch>` 在构建 `cua`/`cua_cast` 后用 `xcrun clang` 编译 `cua/native/cua_sck.m`（ScreenCaptureKit 采集 + VideoToolbox H.264/HEVC 硬编、按需关键帧与空闲保活）并显式开启 `CGO_ENABLED=1` 构建 `cua_cast`，同时加入 `core/cuares` 的 cua 包释放白名单；xcrun 或原生二进制不可用时回退 FFmpeg / MCP。`cua_cast` 新增 `control` 流支持多显示器与 Agent 虚拟屏切换、流内画质切换（省流 30fps / 均衡 60fps / 高清 60fps HEVC）及 macOS 进程内 CGEvent 原生直投（非原生回退 MCP 并按驱动 schema 过滤参数）。另修复 Windows 构建残留 `rsrc_*.syso` 覆盖 MyGo 图标与版本资源的问题（`cli-windows-amd64` 构建后自动清理，`mygo-windows-amd64` 构建前清理）。**生效需重新构建 Desktop / 重启 pod。**
- **桌面与移动端标签会话恢复（TabSession）**：桌面 `gui`、iOS 与鸿蒙工作区 WebView 按服务器 origin + uid 持久化最后站内地址与 `sessionStorage` 工作副本（登出清除，不写正式 Profile），冷启动新 WebView 直接恢复上次站内地址并在 documentStart 写回 sessionStorage，语义与浏览器恢复旧标签一致；加载/前台恢复失败面板改为覆盖层不卸载工作区，重试改为重载当前标签地址而非固定回 `/`。契约文档已同步 `docs/development/mobile.md`、`docs/architecture/interaction-exec.md` 与 `docs/development/client-bridge.md`。**生效需重新构建 Desktop / 移动端包。**

## v0.13.3（2026-12-23）

- **移动端认证与网络收口（随本版合入）**：iOS / HarmonyOS 登录态恢复门禁、服务器历史与原生截图桥（ArkWeb 截图）、Android 原生请求补 `Origin` 头；文档补充 main/dev 分支模型与发版流程、移动端认证口径。

- **终端交互层重写为 Bubble Tea v2 内联 TUI（2026-12-23）**：删除逐行 `ReadString` 的旧 REPL，改用 `charm.land/bubbletea/v2` v2.4.1 + `bubbles/v2`（textarea/spinner/textinput）+ `lipgloss/v2` + `glamour/v2`（全部纯 Go，保持 `CGO_ENABLED=0` 静态交叉编译）。形态为 inline（不开 AltScreen）：已完成消息经 Markdown/代码高亮后通过 `tea.Println` 写入终端原生滚动历史，底部动态区只保留「当前流式消息尾部预览 + 多行输入框 + 状态栏」。支持 `Enter` 发送、`Shift+Enter`/`Ctrl+J`/`Alt+Enter` 换行、bracketed paste 多行粘贴进输入框、首末行 `↑/↓` 输入历史、`/` 命令提示、`/agents` `/sessions` 方向键与关键字过滤选择器（plain/管道模式回退为文本列表）、运行中排队与自动续发、spinner/重试提示/agent·model·session·token 状态栏、工具调用/审批等待/错误行内联展示、真实硬件光标（中文输入法候选框位置正确）。同时修复三处旧问题：①多行粘贴后续行互相覆盖 `pending` 丢内容；②`SESSION_STATE` 解析顶层 `last_error` 而真实平台在嵌套 `session.last_error` 导致线上报错不显示（现按 `session` 字段契约解析，`MESSAGE_STATE` 终态快照校准正文）；③中断后立即提交时旧流迟到事件串进新一轮（按 `streamSeq` 丢弃过期事件）。Ctrl-C 契约不变（运行中 `StopSession`+断流、空闲退出；`WithoutSignalHandler` 把信号转模型消息避免 `tea.InterruptMsg` 直接终止程序），管道输入 EOF 且队列清空后自动退出。非 TTY 输出不画动态帧（注意 v2.4.1 `nilRenderer.insertAbove` 为空实现，plain 模式由模型直接顺序写纯文本块，不依赖 `tea.Println`）。执行层与平台接口均未改动，无需重启设备执行层。

- **Dockerfile Go 版本对齐与 CLI 预装包描述清理（2026-12-21）**：`Dockerfile` 的 `GO_VERSION` 从 1.26.2 对齐到 1.27.5（对齐 `go.mod` 1.27.3 / `go.work` 1.27.5）；明确预编译设备程序只随 Desktop 构建内嵌（`core/cuares`，`-tags=aic_desktop`），纯 CLI 不带——清理 `core/cfg`、`core/cuares`、`exec/host/command_preinstall.go` 注释与 README/docs 中 `aic-skill-bin-*.tar.gz` / exe 旁 `skill-bin/` 的过时描述；`Makefile` 的 `skill-bin-%` 不再打包无用的 `aic-skill-bin-*.tar.gz`，`release` 目标同步去掉该产物。

- **图片读取的可解码校验（2026-12-21）**：`fsx` read 图片前先经 `imageutil.IsDecodable` 全量解码校验（PNG/JPEG/GIF 完整解码；webp 解码器覆盖不全时退化为 RIFF/WEBP 容器 magic 与长度校验）。截断或损坏的图片（文件头完好但解不开）直接报错 `not a decodable image (corrupted or truncated)`，不再作为图片附件投给模型（避免上游 invalid image 400，且坏图留在会话上下文反复毒化后续轮次）。补 imageutil / fsx 回归。

## v0.13.2（2026-12-19）

- **桌面原生页面截图**：MyGo 桥新增 `screenshot`，Go 侧通过主窗口 `CapturePage` 返回 PNG data URL，供平台 page screenshot 在桌面端走原生捕获，避免浏览器 getDisplayMedia 用户手势限制。

## v0.13.1（2026-12-19）

- **执行日志回归修复**：`LogPair` 字面量/零值构造的全量恢复在 read 未配置时回落 `os.Open`，不再 nil panic；`LogSpiller.Size` 自身累计字节，VFS Spill 后 Close 前可用；首次 flush 与后续写失败统一 Abort/清理，不发布半截日志。
- **VFS 后台日志延迟发布**：`TaskMeta.DeferLogs` 让运行中的 bg 快照不暴露尚未发布的路径，终态再展示；host 本地日志保持运行中可读。补 OS/VFS 写失败、Close 前 Size、字面量恢复和 deferred logs 回归。

## v0.13.0（2026-12-17）

- **CI 与静态链接收口（2026-12-18）**：CLI 构建不再引 `gui`（`aic_desktop` tag 拆分 `cmd/aic/desktop_ui.go` / `desktop_cli.go`），去掉 `mygo → purego/fakecgo` 依赖，Linux CLI 恢复纯静态（桌面版 Linux 经 MyGo/purego 动态链接 libc，CI 静态检查只保留给 CLI）；Linux 托管探测只认 `aic` 前缀的 cgroup unit（非 aic 宿主服务不误判）；Windows 用例隔离补 `USERPROFILE`（`creds` / `gui` / `cmd/aic`）；`mygo.json` version 对齐 `0.13.0`。

- **依赖升级：vfs v0.1.0 / vsh v0.4.0 / vigo v0.9.0 / vbox v0.5.0 / contrib awk v0.1.1 / contrib jq v0.1.1（2026-12-17）**：`go.mod` 补上 `github.com/veypi/vfs v0.1.0`（vfs 已公开发布），`vsh` 升 v0.4.0（去授权化）、`vigo` 升 v0.9.0（`MountHandler`；`contrib/ufs` 已删）、`vbox` 升 v0.5.0（进程 API 对齐 `os/exec`）；`vsh/contrib/awk` 升 v0.1.1（测试不再依赖 `vsh/policy`，并带上「可取消 + 无进展自限」修复）、`vsh/contrib/jq` 升 v0.1.1（`StatQuiet` → `Stat`）。**独立构建（`GOWORK=off`）已转绿**：`go build` / `go vet` / `go test -count=1 ./...` 全绿，Windows / Linux 交叉编译通过。

- **持久化 FS 切到 vfs（破坏性，2026-12-17）**：`fsx.Env.FS`、`execution.UFSAdapterConfig.Backing`、`HostFSConfig.Backing` 由 `ufs.FS` 改为 `vfs.FS`（绝对虚拟路径；写入口是 `CreateContext` 暂存句柄）。①适配器写路径经暂存句柄发布：写失败后的 Close 改为 Abort，不再发布半截内容；`NewFilePerm` 指定新建文件权限位（cloud 传 0644）。②`OSVFS` 与 `hostfs.View` 实现 `vfs.FS`：OSVFS 暂存写原子替换、Exclusive/ExpectedHash 条件写；View 的 `CreateContext` 映射到 host 写条件（Absent/Hash），读句柄逐次权限复核。③host 的 Checked 原生接口（canonicalize-then-check）不变，规则表门语义不变。**生效需重启设备执行层。**

- **vsh 去授权化适配（破坏性，2026-12-17）**：①`execution.Engine` 不再持有跨用户共享的 vsh Runtime，每次 Exec 用当次会话 FS 显式创建 Runtime/Session（删除 `sessionFSKey` ctx 传递）。②命令准入从 vsh 迁回 pod：注册命令经 `guardedRegistry` decorator 判定（`execution.CommandRequest` / `execution.DeniedError`，经 `commands.RunCommand` 转交，内建命令的 spec 解析不受影响），物理命令由 `resolveFileCommand` adapter 在执行时判定并当次创建 vbox.Cmd；shell 语言内建不再受 exec 准入约束。③curl 由引擎显式注册（`vsh.NewCurl(NetClient)`）。④删除对 `vsh/policy` 的依赖与 `SymlinkFollow` workaround，FS 适配器是唯一进程内路径权威。⑤过宽根走查拒绝移入 `fsx.WalkPolicy`（fs 工具），vsh 侧只保留并发 Gate。**生效需重启设备执行层。**

- **vbox `Cmd` 调用链迁移（破坏性）**：host 原生命令、托管 git/ssh、MCP 与流式服务全部改用
  `Manager.CommandContext`；命令边界通过 `execution.RunCommand` 把 `*exec.ExitError` 转回
  shell 退出码，启动和 I/O 错误保持错误链。vbox `StartOptions/RunProcess/RawOutput/ReplaceEnv`
  不再使用。Windows GBK/UTF-8 逐行文本转码迁入 `execution.TextOutput`，只接普通文本命令
  和托管 git 输出；MCP、SSH/SFTP 与二进制协议流继续原始字节直通。**生效需重启设备执行层。**
- **桌面壳切换为 MyGo 单进程，Electron 整体移除**：原生登录、注册、设置、托盘与平台 WebView 和执行层同进程；macOS `.app` 兼具 CLI 软链，Windows 桌面版为纯 GUI 单 exe，Linux 使用 MyGo 标准包。删除 Electron 壳、Node 测试、`aic ensure/gui/wake` 旧入口和 electron-builder 发布链；CI 改为 MyGo macOS DMG / Windows exe / Linux tar.gz·deb·rpm，macOS 使用 Developer ID + `aic-notary` 公证 profile。
- **分层配置与服务器切换**：`global_config.yaml` 保存本机项与当前服务器，`servers/<key>/config.yaml` 保存各平台凭证和授权；WebView session 按服务器隔离。ServerKey 区分 scheme、端口和路径部署；设备凭证写回纳入统一配置事务锁，避免与授权/设置保存互相覆盖。`AIC_STATE_DIR` 支持同机多实例。
- **CUA 0.76.3 embedded + 预装启动器内嵌**：aic-skills 升 v0.4.13（cua 1.4.0），桌面版内嵌 browser/cua/cua_cast 启动器和 cua-driver 纯二进制；按包释放、恢复执行位并支持重复定版。macOS TCC 归 `com.ivec.ai`，CLI 显式路径和系统驱动保持 standalone。
- **独立构建与 UI 收口**：vigo 升 v0.8.6，使用正式发布的 `flags.ApplyCfg`；`go mod tidy -diff`、全量 Go 测试、MyGo native UI vet、嵌入资源测试和三平台实际打包通过。登录协议列表改为响应式 `ui.For`，三方登录主窗流程与失效凭证重派生同步修正。

## v0.12.4（2026-12-13）

- **桌面登录档案移除 safeStorage / macOS Keychain（2026-12-13，用户定）**：`auth-store.cjs` 档案格式升至 v3，直接以明文 JSON 落盘；目录强制 `0700`、文件强制 `0600`，已有目录也会收敛权限。旧 v2 加密档案视为无档案，升级后需重新登录。代价是 access / refresh token 对本机用户与 root 可读；不再出现 `ivec Safe Storage` 钥匙串授权弹窗。新增 `auth-store.test.cjs` 覆盖明文落盘、权限、恢复与旧档案作废。

- **桌面端升级 Electron 45.7.0，Bundle ID 统一为 `com.ivec.ai`**：保留 Electron 45 与新 appId；桌面端不接入系统 Passkey 登录。签名材料 `desktop/build/*.p12` / `*.provisionprofile` 加入 `.gitignore`，避免私钥与 profile 误入仓库。

- **修复桌面三方登录回跳地址**：OAuth state 的 `redirect` 从绝对 URL 改为站内 `/u`；服务端 `safeRedirect` 会丢弃绝对 URL 并回退到 `/vb`，导致授权完成后落错页面。登录窗统一经 `remoteLogin` 发起并直接展示失败原因，不再因错误重载页面而擦掉提示。

## v0.12.3（2026-12-12）

- **fs rg 切换为 vsh 内建 rg 执行（2026-12-12）**：删除 `exec/fsx/rg.go` 原有的独立走查/扫描实现，搜索与列举统一在 vsh rg 上运行（`--json` message 流，列举为扩展 path message）；新增 `gbfs_adapter.go` 把 `env.FS`（hostfs View / 云端 UFS）适配为只读 gbfs 文件系统，授权边界不变。fs 侧只保留参数映射、结构化输出与预算、跳过留痕聚合：limit/128KB 预算到达即取消 vsh 侧走查与流水扫描。新行为：支持 .gitignore/.ignore（含多仓嵌套）、>16MB 文件不读内容（note 计数）、glob 支持 `**`；limit 提前终止为「有界领先」（走查最多领先一个扫描窗口 + ReadDir 预取），`rg_test.go` 的提前终止用例相应改为断言「100 目录的树不做全树走查」。实测全树（/Users/veypi/ivec）内容搜索 localFS 10.47s → 2.55s。

- **依赖升级 vsh v0.3.8**：`rg --json` 从兼容桩变为真实实现（begin/match/context/end message 流 + `{"type":"skip"}` 扩展消息），候选文件先嗅探后全读（64KB 采样判二进制、`--max-filesize`、`--skip-minified`），走查逐目录识别 `.git` 边界使多仓工作区各仓 `.gitignore` 生效；rg 并发化（`--threads`/`-j`、`--max-depth`、`--ignore-dir`、`--max-dir-entries`，顺序与并行输出逐字节一致且可提前终止）；移除 rg 文件索引能力（`commands.FileIndex` / `WithFileIndex`）；非交互输出默认剥离 ANSI 转义序列（`Config.PreserveANSI` 可保留）。

- **依赖升级 vigo v0.8.5**：公开错误文案与内部原因分离——`Error.Message` 只承载可公开内容，`WithError` 保存的内部 cause 仅进日志与 `Unwrap` 错误链；删除 `Error.Public()` 及按 4xx/5xx 推断公开策略。

- **依赖升级 aic-skills v0.4.12**：`office_studio` 接入 CSV（打开 / 编辑 / 保存 `.csv`，与 xlsx 同一套编辑器契约）。

- **CI 三处修复**：①Linux 静态链接校验路径改为 `resources/cli/aic`（v0.12.2 目录搬迁后随包路径变更）；②`cli-install.test.cjs` 的 macOS cua-driver 软链断言前归一化路径分隔符（Windows runner 上 `path.join` 产反斜杠，原断言只在 mac/linux 通过）；③darwin CLI 改在 ubuntu runner 上交叉编译（macOS arm64 runner 容量紧张，cli job 曾排队 15 分钟拿不到 runner 被取消，连带拖垮发布）。

## v0.12.2（2026-12-11）

- **常驻索引整体移除（2026-12-11）**：删除 `exec/indexer`、文件名/内容候选索引、watcher、内容提取及全部预算/降级/恢复逻辑，`index_disabled`、`index_max_bytes` 与相关配置 API 一并移除；`fsx` 与 `vsh` 的内容搜索和文件列举统一实时走查。保留 `walkrules`、走查取消/并发限制和 3GiB 通用堆软上限，删除仅索引使用的 `fsnotify` / `fsevents` 依赖。

- **命令面与安装目录收敛（2026-12-10，用户定）**：①`start/stop/restart` 的 `exec` 目标词删除 —— 就是 `aic start [-foreground]` / `stop` / `restart [-foreground]`，install.sh 的 unit/plist 与 Docker ENTRYPOINT 同步改成 `start -foreground`；②**只有一个 Go 二进制 `aic`**：`aic-backend` 名字取消，桌面壳与终端共用同一份（dev = `desktop/bin/aic`，打包 = `resources/cli/aic`，壳按相对路径定位），Makefile 的 `backend-bin` 产出它、`cli-bin` 仅为其别名，electron-builder 不再单独打 `resources/backend`；③安装改为**统一安装 bin 目录** `~/.aic/bin`：`aic` 与 `cua-driver` 软链进去（不复制、不往 /usr/local/bin 放东西），再把该目录加入用户 PATH（macOS `~/.zprofile`、Linux `~/.profile`、Windows 用户 Path）；只在打包好的 app 里执行，dev 不装。统一 bin 目录只放**用户直接调用的命令**，pod 拉起的内部运行时（Chrome 等）不进 PATH；④**agent-browser 不再随包分发** —— browser 技能包早已改用预装的 `bin/browser`（aic-skills 的 Go 程序），`agent-browser` 在仓内没有任何消费者：删除 `desktop/agent-browser.json`、`scripts/sync-agent-browser.mjs`、extraResources、before-pack / after-pack 的同步与校验、`AIC_AGENT_BROWSER_PATH` 注入与 `runtime-paths.cjs` 的文件名表。

- **修复桌面升级后连不上（2026-12-10 实机定位）**：①**子命令 stdout 与日志分流**——`config get` / `ensure` / `status` 等机器可读输出不再混入 zerolog 告警行：此前只要配置有告警（老 config.yaml 的字段重排就会触发），`JSON.parse(stdout)` 就失败，壳的 ensure 因此静默失败、凭证写不进 config.yaml，后端反复 `key is empty`；②壳 `boot()` 不再把 `activate()` 的错误吞成「设备未连接」，真实原因写进 `lastError` 并进控制台；③`aic start -foreground` 的参数解析：Go flag 包遇位置参数即停止解析，`-foreground` 可能落进位置参数 → 两种顺序都接受，补回归用例；④**删除 `desktop-host` 私有 stdio RPC**——ensure 改为只写盘、不回显凭证后，这条通道交给子进程的 `credential` 恒为空，`host.StartWithKey` 直接 `key is empty`，原生桌面模式的执行层必挂；且凭证既已落盘，stdio 再发一遍纯属第二条凭证通路。现在壳统一 `spawn(aic, ["start", "-foreground"])`（`AIC_DEVICE_TYPE=desktop`），子进程自读 `config.yaml`；删除 `cmd/aic/desktop_host.go`、`desktop/host-rpc.cjs` 与 `native-app.cjs` / `main.js` 的 bootstrap 接线、`native-auth.cjs` 的 `hostBootstrap` 别名；⑤**设备健康判定改回从 config.yaml 取凭证**（本轮引入的回归）：壳不再自存设备凭证后，`localStatus()` 在原生模式曾硬传 `key=""` → `running` 恒 false → 巡检判定“设备断连”→ 启动 10s 后自己切到重连界面（后端其实连得好好的，state.json connected=true）。现在凭证统一从 `aic config get` 读（只在主进程内用于判定已绑定，`composeLocalStatus` 只产出布尔与 host_id）。

- **core/creds 统一设备凭据 + 桌面安装带 CLI（2026-12-10）**：新增 `core/creds` 与 `aic ensure` 子命令（stdin 收 access_token + client_* + device_uuid → 派生并写回 `~/.aic/config.yaml` 的 `key`，凭证不回显；本地现有凭证仍有效则 reused 不换代，复用校验只上传前三段 JWT，第 4 段 secret 不上 wire）。`core/creds` 的导出面只有 `Ensure`——交互层与执行层各自从 `cfg.Global.Key` 读同一份凭据，不再多一层 Load/Parse/HostID/Bearer 转发。桌面壳不再直接调 `/api/nc/ensure`、不再把设备凭证存进 safeStorage 档案：改调 `aic ensure`（`backendCmd` 通道），壳只留 host_id/uid 元信息；删除 JS 侧不再使用的 `validateDeviceProfile`（凭证形态校验归 core/protocol）。打包：桌面构建产出唯一的 `aic` → `resources/cli/`，由 `desktop/cli-install.cjs` 软链进 `~/.aic/bin` 并加 PATH（只覆盖本应用 marker 管理的目标，不碰别人的 aic；失败只记日志不阻塞启动）。check-asar 增加 resources/cli 校验。

- **死代码与冗余清理（2026-12-10 审查，`deadcode` 全仓扫 + 跨仓消费核实）**：①`exec/fsx/readbin.go` / `writebin.go` 整文件删除（`ReadBin` / `WriteBin` 及其内部助手零调用）；②`exec/fsx/rg.go` 的 `rgWalkDepth` 包装删除（无人调用，直连 `rgWalkDepthRules`）；③`exec/host` 的 `newCloudFS` + `staticTokenProvider`（只有测试用的静态凭证装配壳）与 `attachFileURL`（工具结果早已不默认带 `file_url`，生产零调用）删除；④`exec/indexer` 的 `indexCandidateVisible` 已被 `indexScope.visible` 取代，旧实现移入测试作为差分参考，不再占生产文件；⑤**无消费者的导出 API 删除**（用户定：不保留兼容面）：`core/protocol` 的 `ParseAgentVersion` / `MajorVersionMatch` / `RtcInSubject` / `UserAllowPattern` / `HMACSHA256`，`exec/execution` 的 `WithOwner` + `WithGrantApproved` 合并为 `WithIdentity`（引擎按 `ExecRequest` 注入的唯一入口，不是兼容包装）。保留 `ComposeDeviceCredential` / `NatsSign` / `SignRtcTicket` / `execution.Analyze` / `fsx.RunFS` —— 均为 aic 仓在用的实现。文档同步：AGENTS / overview / release / hosts-tools / managed-ssh / todo 等旧 `libs/`、`cli/`、`cfg/` 路径改为现行四层结构；README 中英文的快速开始与命令面改为显式 `aic bind` + `aic start -foreground`（bare `aic -key` 在交互式 TTY 下已进 REPL，不再是连接运行）。**下游仓同步**：aic 仓 42 个文件的 `aic-pod/protocol` / `aic-pod/cfg` / `aic-pod/libs/*` import 改为 `core/protocol` / `core/cfg` / `exec/*` —— 目录搬迁后 aic 仓一度编不过，验证必须包含下游仓的 `go build` + `go vet`（vet 才会编译测试文件）。

- **目录搬迁为四层（2026-12-10，纯搬迁、行为不变）**：`cfg → core/cfg`、`protocol → core/protocol`、`libs/* → exec/*`、`cli → cmd/aic`、根包装配（init.go / wake.go）→ `exec/pod`。包名全部不变，只改 import 路径；`client-bridge/` 保留原位（JS/Swift 共享，被 desktop 与移动端工程引用）。构建链同步：Makefile `MAIN_DIR=./cmd/aic` 与 LDFLAGS 的版本注入路径、go-winres 的相对资源路径、CI 测试包路径。回归：`GOWORK=off go build ./...` + 各包测试全绿，linux/windows 交叉编译通过。

- **生命周期命令与 bare `aic` 语义（2026-12-10）**：新增 `aic start [-foreground]` / `stop` / `restart` / `status` / `gui`（`cmd/aic/lifecycle.go`）。bare `aic` 不再前台阻塞：交互式 TTY → Agent REPL，非交互（管道/服务管理器/CI）→ `start`（非前台）。前台运行必须显式 `aic start -foreground`；无托管不做后台化；托管探测 = Linux systemd（`AIC_UNIT` 覆盖 → 当前进程 cgroup 里 `aic` 前缀的 unit → 回落 `aic-pod.service`；非 aic 前缀的宿主 unit 不认）/ macOS launchd（`~/Library/LaunchAgents/ai.ivec.aic-pod.plist`）；无托管时 `stop` 按 `state.json` 的 pid 发 SIGTERM。互斥与防误杀：`state.json` 新增 `exe`（写入进程自己的 `os.Executable()`），`start` 拒绝已有存活实例，`stop` 拒绝对身份未核实的 pid 发信号；旧版无 `exe` 的状态文件退回进程 comm 核验（沙箱里 ps 可能被拒 → 判为未核实）。`exec/host` 新增导出 `ReadState()`。回归：`cmd/aic/lifecycle_test.go`。

- **CLI 交互层（终端 Agent REPL，2026-12-10）**：新增 `interact/` 包（会话客户端 + SSE 解码 + REPL + 选择记忆）与 `aic agent [-agent <id>]`。凭据 = 设备凭证前 3 段 JWT 当 Bearer（`core/protocol.ParseDeviceCredential().AuthToken`），不需要用户登录态；走 `/api/ai/agents` 选 agent、`POST /api/ai/sessions`（`stream=true`，SSE）流式渲染。Ctrl-C：运行中调 `POST /api/ai/sessions/{id}/stop` 并断流，非运行状态退出。斜杠命令 `/new` `/agents` `/sessions` `/model` `/quit`；选择记忆 `~/.aic/agent.json`（只存 id，不含凭据）。与执行层正交：不做本地执行、不转发命令、不展示执行层状态。401 → 提示重新 `aic bind`；403 → 提示设备凭证尚未开通 AI 能力接口。回归：`interact/interact_test.go`（含 httptest 假平台与运行中 Ctrl-C）。

- **exec 注入平台会话身份（2026-12-10）**：设备端 exec 每次执行注入 `AIC_USERID`（平台用户 id）与 `AIC_SESSIONID`（会话 id），与 cloud 端同名同义。取值来自已认证信封（`Caller.Subject` / `Caller.Origin`）——不经脚本参数，脚本改不了自己的归属。`AIC_` 前缀避开设备本机同名变量；本机若已有同名变量，以平台值为准。回归：`exec/host/unified_test.go` 的 `TestExecSessionIdentityEnv`。

- **进程内递归走查可取消 + 走查闸门（2026-12-08）**：桌面端 `aic-backend` 长期 900%+ CPU 的事故根因——exec 的 vsh 内建命令与 fs 工具都在 pod 进程内跑，`rg` / `grep -r` / `find` / `du` 的遍历与读取循环从不查询 `ctx`，`bg kill` 报 `kill-unresponsive`、进程仍占满约 10 核；且走查大量分配内存，GC 把所有核铺满。修复：①vsh 共享文件访问助手与各走查器循环查询 `ctx`（`vsh` 侧改动）；②fsx `rgSearch` 逐文件查 `ctx`；③新增走查策略（`commands.WalkPolicy`）：拒绝以家目录及其祖先为根的走查、并发走查上限 2（排队 30s 超时报错，嵌套不死锁），fs rg 与 exec 共用；④重活观测：fs rg 扫描 ≥ 2000 文件或 ≥ 5s 记一行；exec 跑 ≥ 10s 记一行（脚本开头 + 耗时）——实现收到共享的 `exec/execution`（`EngineConfig.HeavyRunLogDuration` + `Logf`），设备端与 cloud 共用一份实现。回归：vsh `internal/builtins/walk_policy_test.go`、pod `exec/fsx/walk_policy_test.go` 与 `exec/host/walk_policy_test.go`。

## v0.12.1（2026-12-10）

- **构建统一静态链接（`CGO_ENABLED=0`）**：linux-amd64 产物此前是在 ubuntu runner 上**原生**编译，CGO 默认开 → 动态链接 glibc 且要求 **GLIBC_2.34**，CentOS 7（glibc 2.17）等老系统根本跑不起来；而同一批的 linux-arm64 因为是交叉编译反而是静态的——同一 release 里两种链接方式。现在 Makefile 统一 `CGO_ENABLED=0`，**所有平台产物（CLI、桌面端后端、预装包设备程序）纯静态**，不绑定 glibc 版本。代价是 Go 走纯 Go DNS 解析器（读 `/etc/resolv.conf` + `/etc/hosts`，不走 NSS 模块）——对设备场景无影响。CI 加一道闸：linux 产物若检出动态链接则直接失败，防回退。
- **依赖升级 vsh v0.3.7**：**递归走查响应取消**——`rg` / `grep -r` / `find` / `du` / `chmod -R` 等走查此前只在命令入口拿 `ctx`，遍历与读取循环里从不查询，cancel / 超时 / 断连对大目录完全失效（2026-12-08 实测：整家目录 `rg` 在 `bg kill` 之后仍占满约 10 核，任务状态 `kill-unresponsive`）。现在共享文件访问助手与各走查器的递归入口、条目循环都查询 `ctx`，取消后立即返回。另新增走查策略注入点（`commands.WalkPolicy`）。
- **依赖升级 vigo v0.8.5**：**5xx 响应不再泄露内部细节**——`Error.WithError` 附加的内部原因（SQL / 驱动错误 / 内部标识）此前直接进响应体，服务端异常时等于把内部结构回显给调用方；现在内部细节只进日志，响应体走 `Error.Public()`（5xx 只给固定文案，4xx 附加说明保留）。

- **递归走查闸门（2026-12-10）**：进程内递归走查（`fs rg` 与 `exec` 的 `rg` / `grep -r` / `find` / `du`）会在 pod 进程内读遍整棵子树并大量分配，GC 能把 pod 自己的 CPU 铺满所有核（2026-12-08 实测：4 条并发整家目录搜索 ≈ 10 核，`aic-backend` 911%）。现在接入 vsh 的走查策略：拒绝以**家目录及其祖先**为根的走查（子目录不受影响），并发走查数封顶 2，排队超过 30s 直接报错而不是无限等。
- **重活观测日志（2026-12-10）**：pod 日志原先不含 exec / fs 的具体内容，高 CPU 事故无法定位到是哪次调用。现在 `exec` 运行超过 10s 记一行（耗时 + 脚本开头 120 字符），`fs rg` 扫描文件数超 2000 或耗时超 5s 也记一行。

## v0.12.0（2026-12-08）

- **本次 Release 同时包含 v0.11.3 未推送的 13 个提交**：会话制凭证退役（`s1.` CONNECT envelope 删除、设备凭证统一）、iOS Apple 登录与 Watch 附属端、鸿蒙华为账号登录、三端设备级主题与界面语言、Desktop / iOS 原生 page storage。**含破坏性变更，服务端需 aic ≥ v0.20.1（Session Host 已退役）；旧 pod 的 session 模式已无服务端支持。**

- **设置面部分提交不再清空 work_dir / exec_timeout（2026-12-06）**：`SettingsUpdate.Apply()` 原先对这两个字段无条件覆盖（其它字段都是「空 / nil = 不改」），只提交 `host` 之类的部分 JSON 会把工作目录与 exec 超时回落成默认。改为空串 = 不改，显式给值照常覆盖；桌面设置窗发全量 JSON，行为不变。回归 `cfg.TestApplyPartialKeepsWorkDirAndTimeout`。

- **CLI 新增 `aic version` 子命令（2026-12-06）**：打印客户端版本（原先版本只在启动日志里）。一键部署脚本用它做下载自检与结果回显。

- **Release 增加 `sha256sums.txt`（2026-12-06）**：`build.yml` 的 release job 对全部资产生成 sha256 清单；`notarize-finalize` 补传 DMG 后按 Release 当前资产整体重算（否则清单对补传的包失真）。一键部署脚本（`https://ivec.ai/install.sh`，源码在 aic 仓 `ui/install.sh`）下载 CLI 后按文件名取行校验。

- **iOS / HarmonyOS 工作区加载态统一（2026-12-06）**：服务器不可达时网页加载不出来，网页里的设置入口也不存在，所以壳自己留出口。三态两端一致：加载中（进度 + 打开原生设置）、加载失败（重试为主操作，设置 / 退出登录为出口）、就绪（撤遮罩由网页接管）。加载超时 20 秒，按「连不上服务器」处理（原因 `native.network_error`），页面开始 / 结束 / 出错都会重置或清掉计时，不允许遮罩无限期挂着；重试是重新加载工作区地址而非刷新失败页；失败面板的「退出登录」只清本机登录态（`signOutLocally`），不等服务端吊销；页面内 JS 报错不阻塞工作区，改用顶部可关闭的错误条。设计与口径见 `docs/development/mobile.md`「工作区加载态」。**未做真机 / 模拟器验收。**

- **依赖升级（2026-12-06）**：`go.sum` 去掉 aic-skills v0.4.9 与 vigo v0.8.3 的旧条目（对齐 aic-skills v0.4.10、vigo v0.8.4）。

- **文档：交互层与执行层分层设计稿（2026-12-06）**：新增 `docs/architecture/interaction-exec.md`，状态「尚未实现」，只记录已定结论，不含实现。

- **桌面端打包白名单修正（2026-12-08）**：`electron-builder.yml` 的 files 列表仍写着改名前的 `session-rpc.cjs`，且漏了新增的 `page-storage.cjs`——两者都被 `main.js` 直接 require，打包后 `check-asar` 校验失败（三个桌面作业全挂）。已改为 `host-rpc.cjs` + `page-storage.cjs`。

## v0.11.3（2026-12-06）

- **破坏性：会话制凭证退役，统一为 vbase 静态 / 派生设备凭证（2026-12-05）**：删除 `protocol/session_cred.go`（`s1.` CONNECT envelope）与 `libs/host/session_config.go`；Pod 只认 vbase 设备凭证 `<host_id>.<四段 credential>`，新增 `libs/host/identity.go`（第 4 段 `client_secret` 只在本地派生 K_tool / RTC 票据，绝不出设备；HTTP Bearer 用前 3 段 JWT）。CLI 子命令 `desktop-session` 更名 `desktop-host`，桌面端 `session-rpc.cjs` 更名 `host-rpc.cjs`；桌面端自有落盘目录改为 `~/.aic/desktop`（与 pod 的 config / state / log 同级）。移动端（Android / HarmonyOS / iOS）认证同步改造。**需升级到本版客户端；服务端需 aic v0.20.1（Session Host 已退役）。**

- **iOS Apple 登录与 Watch 附属端（2026-12-05）**：Apple 原生登录走 `POST /api/auth/thirdparty/nonce` + exchange，并用 `login_client_*` 声明登录来源；新增 `mobile/ios/IvecWatch`（watchOS 10+ 单 target）：Agent 轮盘与实时语音——iPhone 持有登录态、Agent 列表与 realtime sessionID，Watch 经 WatchConnectivity 取当前 access token 与已准备好的会话后直连平台 WebSocket（音频不经 iPhone 中转；refresh token 永不下发，access token 只在 Watch 内存）；新增 `Shared/WatchContract.swift` 与 `scripts/test-watch.sh`；设备偏好（主题 / 语言）统一走 `PreferenceStore`。

- **HarmonyOS 华为账号登录与设备偏好（2026-12-05）**：新增 `HuaweiSignIn`（Account Kit）——`POST /api/auth/thirdparty/nonce` 取一次性 nonce → SDK 返回 idToken → exchange（`provider=huawei`、`client_type=app`）；设备级主题 / 语言偏好落地；新增手工签名安装脚本 `mobile/harmonyos/scripts/sign-install.sh`。

- **Android 桥能力与登录来源对齐（2026-12-05）**：`AuthManager` / `AuthModels` / `CredentialStore` 对齐 vbase v1.8.9 的登录来源四件套（`client_id` 每安装实例唯一，持久化在偏好文件）与设备凭证接入。**仍未经过 Gradle 构建验证。**

- **client-bridge 共享文案补 Watch 与华为账号字符串（2026-12-05）**：`client-bridge/l10n.json` 与三端文案源同步。

- **Desktop / iOS / HarmonyOS 设备级主题与界面语言**：三端原生设置与 Web 设置、主题/语言快捷入口读写同一份壳偏好，支持主题 `auto/light/dark` 与语言 `system/zh-CN/en-US`，实际变化后双向同步。`window.aicHost` 在文档开始注入 `preferences` 快照，开放四个 get/set 方法和 changed 事件；非法值拒绝、同值 no-op、写入失败不假成功，切服切账号保留。Desktop 使用原子 JSON 存储与 `nativeTheme`，原生登录/设置同步语言；iOS 统一 PreferenceStore；HarmonyOS 使用 `javaScriptOnDocumentStart`，注入仅匹配受信任平台 origin。**需使用新客户端构建；未做三端真机/实机验收。**

- **Desktop / iOS 原生 page storage（2026-12-05）**：`window.aicHost` 新增独立 `pageStorage` 能力与 `fs` 原语对象，网页 `/fs/page` 逻辑路径不变。Desktop 使用单一设备根 `~/.aic/page_storage/`，iOS 使用 App 沙盒 `Library/Application Support/page_storage/`；均不按服务器或 uid 分目录，切服/切账号不迁移或删除。实现 stat/list/mkdir/create/remove、256KiB 分块读和临时文件事务写；路径限制在专用根内，原生失败不回退 OPFS。Desktop 72 项 node 测试通过；iOS PageStorage 8 项、ServerOrigin 17 项、全量 Swift 类型检查与完整 Debug 构建通过。协议详见 `docs/development/client-bridge.md`。**Desktop 需重新构建并重启，iOS 需安装新构建。**

- **iOS P0 构建与安全闭环（2026-12-05）**：服务器身份统一按完整 origin（scheme + host + effective port）判定；Keychain 登录档案改用完整 origin 键，避免同主机不同端口串号；WKWebView 站内导航与 `aicHost` 共用 origin 规则，桥只接受受信任主框架调用，iframe 不能绕过页面脚本直调原生方法。修复首启协议原先只在登录后展示的问题，现为「同意 → 登录 → 工作区」。新增 `scripts/test-security.sh`，17 项 origin / 档案隔离回归通过；全量 Swift 类型检查、完整 Xcode Debug 模拟器构建、安装启动及干净模拟器首启冒烟通过。登录 / 刷新 / 账户切换全流程和真机验收仍待做。受沙箱限制的 exec 环境会使 Xcode Build Service 在编译前崩溃，完整构建需在非沙箱终端运行。
- **HarmonyOS P0 客户端（2026-12-04）**：新增 `mobile/harmonyos/` API 26 Stage 工程，使用 ArkUI / ArkWeb 承载平台工作区；实现首启协议、密码 / 验证码 / redirect 第三方登录、Asset Store 安全档案、Cookie 镜像、singleflight 刷新、设置、账户操作和统一 `window.aicHost`。桥按平台 origin 白名单与实际调用 frame 双重校验，认证代次守卫防止切服 / 登出后的旧响应写回。共享三端文案与品牌资产。DevEco 26.0.0 + SDK 26.0.0.105 的 Debug / Release 未签名 HAP 均构建成功；未做模拟器 / 真机验收，未生成 signed.app，阶段 6 能力仍为 false。

## v0.11.2（2026-11-30）

- **新增 `libs/walkrules`：目录遍历/索引的统一跳过规则（2026-11-30）**：一处定义、两侧共用——
  `fsx` 的 rg/ls 走查与设备端常驻索引（`libs/indexer`）必须用同一套规则，否则索引的候选集会漏掉
  走查能搜到的文件（2026-11-29 实测：`vhtml/dist` 里 3 个文件因两侧口径不一致被漏掉）。三条规则：
  隐藏目录（`.` 开头，`--hidden` 除外）、自定义忽略目录（`node_modules`/`vendor` 等，可配置）、
  规模限制（默认 500 子节点 / 10 层深，泛化捕获「名字不叫 node_modules 的大树」）。刻意不含
  `dist`/`build`/`target`/`coverage`——那些常是用户自己的业务目录，一刀切会误伤。被跳过的目录必须
  留痕（结果提示 + 指令的 `SkippedDirs()`），用户能知道「这里没搜」。
- **常驻索引规模上限与降级（2026-11-30）**：索引是「每个可索引文件 × 每文件三元组集合」的结构，
  实测放大 24–38 倍（1MB 语料 → 24–38MB 堆）；工作区动辄几 GB，全量建索引会把设备内存吃到几十 GB
  （2026-11-29 实测：work_dir 下 9.3GB 语料 → 索引堆 7.6GB，叠加事件风暴后整机 swap 打满）。现加
  内容三元组预算 `maxIndexedBytes` 384MB：超限时索引降级为「只收文件名、不收内容三元组」——文件名
  模式（`rg -g`）仍加速，内容模式退回实时走盘，rg 结果正确性不受影响（索引只是候选加速器）。预算
  定值依据（pod 真实坐标系实测，348.7MB 语料）：预算 64MB → 索引堆 407MB 但查询候选 ≈ 全量（白建）；
  预算 384MB → 索引堆 2118MB、内容查询候选 93（完全加速）；候选数据结构由 cmap 改有序 slice，更省内存。
- **pod 堆软上限 3GiB（2026-11-30）**：`init.go` 新增 `MemoryLimit = 3 << 30`，pod 启动与
  desktop-session 都调 `debug.SetMemoryLimit`（Go 软限：堆逼近时 GC 更积极，不是硬杀）。2026-11-29
  实测：桌面端内嵌 pod 因常驻索引 + 事件风暴吃到 112GB，把整机 64GB 内存与 40GB swap 全耗尽。3GiB
  的构成：全覆盖内容索引约 2.1GB（348.7MB 语料实测）+ 约 900MB 给命令表、MCP 连接、执行缓冲与 GC 余量。
- **技能包命令表配置失败重试改为指数退避（2026-11-30）**：坏配置连续失败时间隔 30s → 60s → …
  → 10min，不再每 2 秒全量重建命令表（2026-11-29 实测：manifest 字段不兼容导致 pod 每 2 秒重试一次，
  累计 35806 次，CPU 与内存一起被拖垮）。配合 aic-skills v0.4.10 的 manifest 宽容解析（未知字段
  忽略、废弃结构仍报错），平台新增字段不再让设备把整包判为非法。
- **破坏性变更：设备设置面字段重排（2026-11-30）**：`index_roots`（数组）移除，改为常驻索引两个
  旋钮 `index_disabled`（总开关）/ `index_max_bytes`（内容预算，0 = 内置默认，-1 = 只索引文件名）
  与遍历规则三个旋钮 `walk_ignore_dirs` / `walk_max_children` / `walk_max_depth`。旧 `settings.json`
  的 `index_roots` 字段不再生效（测试版无兼容层）。
- **依赖升级**：`aic-skills` v0.4.9 → v0.4.10（manifest 未知字段忽略 + 会话资源名改回 `sessions`）；
  `vigo` v0.8.3 → v0.8.4（`ufs.Search` 内存护栏：整读上限 8MB / 超限流式 / 走查帽）。

- **断网点「登录」一点反应都没有（2026-11-29）**：按下按钮后既看不到反馈也看不到错误，三个问题叠在一起：
  - **等太久**：登录请求走通用 `request()` 的 20s 超时，平台不可达时既不立刻失败也不给提示。现在登录类操作
    （密码/验证码/注册）**先探平台可达性**，不可达直接回本机网络错误码（秒回）；请求本身的超时也收短到 10s。
  - **失败后又等一轮**：登录失败的 catch 里还会 `await bootstrap()`——断网时这是一整轮超时（配置 20s + 探测
    5s），体感就是「点了没反应」。现在失败原因直接显示，不再自动重载。
  - **错误提示被自己擦掉**：bootstrap 成功时会清空错误区（这是「平台恢复后残留旧错误」的修复），登录失败后
    的重载恰好把刚显示的错误一起擦了。三方登录同一条路径一并修。
  - **按下没有反馈**：请求期间按钮虽被禁用但文字不变。现在按下立刻变「正在建立安全连接…」（失败后恢复）。
  - 回归测试：`desktop/native-app-config.test.cjs` 1 例（登录中的即时反馈文案、失败后不再 bootstrap）；
    Chrome headless 实测：提交后 150ms 按钮文字变「正在建立安全连接…」且禁用，失败后错误区显示
    「无法连接平台服务器…」，1.2s 后仍在（未被擦掉），IPC 序列只有 bootstrap + login_password。
    desktop 71/71。**需重新构建桌面端生效。**
- **平台早就恢复了，登录窗却还挂着「无法连接平台服务器」（2026-11-29）**：两个口子叠加，界面与事实相反。
  - **错误区只写不清**：登录窗的 `error()` 只在有错时写文案，bootstrap 成功后**没有清空动作**——早期一次
    网络失败（用户重启平台服务期间）留下的「无法连接平台服务器」就一直挂在界面上，而此时远端配置早已
    拉到、三方登录按钮都渲染出来了（现场截图：按钮在、错误也在）。
  - **巡检只在登录后跑**：平台可达巡检原本绑在登录态上，未登录时登录窗收不到任何通知，服务恢复后没人
    告诉它「可以重拉了」。
  - 修法：bootstrap 在既无配置错误、也无连接错误时**显式清空错误区**；未登录时不展示上一次的连接错误
    （那是登录态才有的语义）；平台可达巡检从应用启动就跑（不依赖登录态），可达性翻转时通知登录窗重新拉
    状态（连带把旧错误擦掉）。
  - 回归测试：`desktop/native-app-config.test.cjs` 1 例（无错误时必须清空错误区、未登录不展示 state.error）；
    Chrome headless 实测复现：先「平台不可达」（错误文案 + 重试入口可见、无三方按钮）→ 恢复后重新 bootstrap
    （错误区清空、重试入口隐藏、GitHub 按钮出现）。desktop 70/70。**需重新构建桌面端生效。**
- **桌面端接管本机断连处置：设备断连也切连接页（2026-11-29）**：平台页原本不感知本机设备状态——设备
  （Session Host）掉线时页面照常能用，用户对着一个已经掉线的设备继续下指令，直到失败才发现；而页面侧再
  加一层断连提示（横幅或弹窗）也多数看不见（平台不可达时主窗口已被桌面端藏起）。最终决定**全交给桌面端**：
  - **平台不可达**（原有健康巡检）：隐藏主窗口、切原生连接页，连接页显示「平台不可达」。
  - **设备断连**（新增）：读 Go pod 写的 state.json（`localStatus()`），**持续断连超过 10s** 才切连接页
    （设备断连常是瞬时网络抖动，不能一抖就切走整个窗口）；恢复连接后自动回主窗口。
  - **连接页补一个维度**：`state` 增 `device`（connected / running / retrying / last_error），连接页据此显示
    「设备未连接，正在重连…」+ 真实原因；**平台可达与设备已连接是两个维度**，不再混成一句「已连接」。
  - 回归测试：`desktop/native-app.test.cjs` 1 例（设备状态独立于登录态与平台可达性）。desktop 69/69。
    **需重新构建桌面端生效。**
- **桌面端连接页重做：不再谎报「已连接」，服务挂掉自动回连接页，去掉系统工具栏（2026-11-28）**：
  三件事一起改：
  - **登录窗不再谎报「已连接」**：那张卡片原来表示的是「登录态有效」，用户却读作「平台连通」——现场是
    4002 已经停了，登录窗仍显示「已连接 / admin / 本机 Host」。现在把两个维度拆开：`state.reachable`
    （平台可达性，由主进程探测得出）与登录态分开；可达时绿点「已连接」，不可达时红点「平台不可达」+
    「无法连接平台服务器，请检查网络或服务器地址后重试」，主按钮变「重试连接」。
  - **运行中服务挂掉 → 切连接页**：原来只兜住「主框架加载失败」（did-fail-load → loading 页 + 退避复查）；
    页面已经加载之后服务再挂掉，动态组件只是拉取失败（页内一条红条），用户面对的是一个「看起来还能用」的
    工作区，直到操作失败才发现设备早断了。现在主进程持续巡检平台根（8s 起步，不可达退避到 30s）：不可达
    即隐藏主窗口、切到连接页（原生登录窗），平台恢复后自动重载平台页并回主窗口；托盘「打开」在连接模式
    下唤出连接页，而不是把半残工作区摆到前面。
  - **连接页去掉系统工具栏**：macOS 红绿灯换成页面内自绘的圆形 icon 按钮（设置 / 最小化 / 关闭，与平台页
    header 的图标按钮同风格），标题栏同时是拖动区（`-webkit-app-region: drag`）；窗口整体重排（品牌区 +
    状态卡 + 操作区），深浅色跟随系统。窗口一律 `frame: false`（不用 trafficLightPosition 移位：红绿灯能否
    完全移出可视区并不保证）。
  - 回归测试：`desktop/native-app.test.cjs` 2 例（可达性未探测为 null、探测后随状态带出；已登录但平台不可达
    时两个维度都如实带出）。验证：`node --check` 通过、desktop 69/69、Chrome headless 实测两种状态渲染
    （已连接=绿点；平台不可达=红点+提示+「重试连接」；窗口 400x690，内容不溢出、无重叠）。
    **需重新构建桌面端生效。**
- **桌面端断网不再“空壳登录窗 + 永久掉线设备”（2026-11-28）**：两个现象同源——桌面端把
  “本地能拿到的东西”（文案、登录态）与“必须联网拿的东西”（远端登录配置）捆在同一次 IPC 返回里，
  网络一抖就整包丢失；设备侧则把“我方取不到 token”误判成“平台吊销了凭证”。三处收口：
  - **登录窗降级（desktop/main.js、desktop/native-app.cjs、desktop/settings-ui/login.html）**：`native:auth`
    的 `bootstrap` 改用 `fetchAuthConfigSafe()`——远端配置拉不到时返回**降级配置**（保留密码登录，其余
    登录方式/三方按未开启处理）并把失败原因**单独**带回；本地文案与登录态照常返回。渲染层拿到降级配置
    仍能渲染出带标签、带按钮文字的表单，并在错误区给出**本地化文案**（`native.network_error`）与**重试**
    入口。断网时不再只剩一条原始英文 `fetch failed`。
  - **设备侧区分“取不到 token”与“真被吊销”（libs/host/client.go、libs/host/session_config.go）**：新增
    `authTracker` 记录取 token 的成败与连续被拒次数。取 token 失败（网络/平台不可达）导致的鉴权拒绝
    判为**暂时性**：保持重连、状态写“正在重试连接”，网络恢复后设备自动接回；确实提交了有效 token 仍被拒，
    且连续 `authRejectLimit`（3）次并跨过 `authRejectWindow`（15s）才判死（平台侧几十秒的临时故障不该打死
    一台健康设备）。同时给 nats.go 加 `IgnoreAuthErrorAbort()`——默认“同样鉴权错两次就放弃重连”正是断网后
    设备永远回不来的直接原因。状态文案同步按真实根因给，不再一律写“sign in again”。
  - **主进程不再刷未处理异常（desktop/main.js）**：`aic-host:call` 的 `auth_refresh` 改为捕获刷新失败并返回
    `{signedIn:false, refreshFailed:true, error:{…}}`，不再以抛异常形式冒泡（那会在主进程刷
    “Error occurred in handler for 'aic-host:call'” 堆栈）；语义仍是“本次没续上”，页面侧照旧走 /me 复核。
  - 回归测试：`libs/host/auth_tracker_test.go`（暂时性/判死窗口/计数清零/token 恢复）、
    `libs/host/session_token_tracking_test.go`（token 取值成败必须入账）、
    `desktop/native-app-config.test.cjs`（降级配置与本地化文案）。验证：`go build ./...`、`go vet ./libs/host/`、
    `go test ./libs/host/`（除 4 项依赖 `.ssh` 可写的沙箱用例外全绿）、桌面端 `npm test` 64/64。
    **需重新打包桌面端生效。**

## v0.11.1（2026-11-27）

- **iOS 登录态：Keychain 失败不再静默，调试日志不进生产包（2026-11-27）**：三处收口。

  1. **刷新出的凭据存不进 Keychain 时不再静默**：`AuthManager.refresh` 用 `try?` 保存刷新结果——写失败时新凭据只活在内存里，界面照常显示已登录，冷启动又变回未登录，正是本次要修的症状。改为 `try`：写不进去直接失败（与登录路径一致），不再假装成功。
  2. **登录链路的调试日志收进 `AicLog.debug`**：此前直接 `NSLog` 打 server 地址、uid、cookie 名与 HttpOnly 标志——凭据值不进日志，但 iOS 设备日志可被任意进程经 sysdiagnose 读取，这些标识不该进生产包。新增 `Shared/AicLog.swift`（`#if DEBUG` 才输出，Release 下消息不求值），登录/刷新/凭据解析/Keychain/桥接/根视图共 25 处调用改走它；`mobile/ios/IvecAI.xcodeproj/project.pbxproj` 由 `scripts/gen-project.py` 重新生成（脚本按目录递归收集源文件，新文件自动纳入）。
  3. **凭据缺失的三种原因拆成三种错误**：cookie 缺失 / cookie 不是 HttpOnly / cookie 值为空原来都报 `missingCredentials`（同一句文案），排查时分不出是哪一种——新增 `insecureCredentials` 与 `emptyCredentials` 两种错误与对应文案。

  另外：`keychain-access-groups` 声明（`IvecAI/IvecAI.entitlements`）从「只在 Debug 配」挪到 Debug 与 Release 共用的 target 配置——模拟器走 ad-hoc 签名（`CODE_SIGN_IDENTITY="-"`）、真机走正式签名，两种签名方式都得声明访问组，否则 `SecItem*` 一律 -34018（errSecMissingEntitlement），登录态存不住。验证：`xcrun swiftc -typecheck`（iOS 模拟器 SDK，全量源文件）无错误无告警。

- **会话语义订正为 conversation（2026-11-25）**：平台侧会话模型已统一为 Conversation/Item——**会话 id 的值不变**，只是语义名从 session 换成 conversation。本仓同步口径：①`protocol/rtc_ticket.go` 注明票据里的 `session_id` **JSON 键名保持不变**（它是签名载荷的一部分，改键名会让在途票据与历史签名向量失效），只更新语义注释；②票据校验失败的文案由 `Invalid session identity` 改为 `Invalid conversation identity`；③`docs/reference/hosts-tools.md` 补 page 通道的载荷字段 `conversation_id` / `owner_conversation_id`，`docs/reference/host-sandbox.md` 与 `libs/execution/tasks.go` 的会话归属表述同步。**工具请求协议零变化**（`protocol/tool.go` 不含任何会话字段），平台版本闸 `MinPodVersion` 维持 v0.11.0 不变，设备端无需为本次改动升级。

## v0.11.0（2026-11-20）

- **原生登录窗重做（Desktop，2026-11-17）**：登录页改为独立小窗（400×690、居中、顶部对齐），不再塞进主窗口的平台视图；未登录与登出时主窗口隐藏，登录窗独占前台（不再出现「工作区还在 + 登录窗浮在上面」）。界面改为平铺：去掉外层卡片（无背景/边框/阴影），品牌与表单直接铺在窗口底色上（底色对齐平台图标 #f1f8ff）、输入框改白底；标题与提示文案去重；切换密码/验证码/注册时品牌区不动（`justify-content:flex-start`），不再整页上下跳，表单高时仍可滚动但不显示滚动条。删除底部平台服务器地址；品牌区改用平台图标（`app://aic/assets/*` 新增资源目录）。三方登录按 `/api/oauth/providers/public` 渲染已启用提供商（本地图标微信/钉钉/飞书，其余用 Font Awesome 品牌字形，未知回退文字按钮），点击经 `/api/auth/authorize/thirdparty` 换授权地址，**在主窗口内以平台网页流程完成 OAuth（11-18 二次修订：不再单开授权窗）**，回调后 `credentialsFromCookies` + `auth.adopt` 接管会话并激活 Host。授权页加载失败不再白屏；登录失败按业务码显示本地化文案，不再冒 IPC 包装字符串。另修主进程 `openAuthWindow` 里的语法错误（多余括号导致 Electron 启动即崩、设备掉线），并新增「桌面主进程与 preload 脚本语法可解析」用例外兜。测试：desktop 60 项全绿；渲染用 headless Chrome 实拍核对。**桌面端需重新打包生效。**

- **移动端壳收敛到 `aicHost`（阶段 5 第一版，2026-11-17）**：iOS 侧删除旧 `ShellBridge` 消息（`auth.token` / `auth.signedOut` / `page.error`）与壳内第二份文案表，`L10n.swift` 删除、文案改读 `client-bridge/l10n.json`（构建时打进 App 包）；新增 `IvecAI/Shared/AuthManager.swift`（原生认证管理器：access/refresh token 存 Keychain，刷新 singleflight，刷新后向 WebView 重新下发 cookie）、`AuthModels.swift`（凭据模型 + JWT / Set-Cookie 解析）、`AuthStore.swift`（按服务器隔离的登录档案）、`AicHostBridge.swift`（`window.aicHost` 实现：能力探测、`call` Promise 回执、`on/off` 事件）与 `AppCoordinator.swift`（桥方法接线）；工作区只留平台 origin，站外链接交给系统（原生桥只注入受信任 origin）。Android 侧新建 `mobile/android/`：同一套 `window.aicHost` 协议（`@JavascriptInterface` + `WebViewCompat.addDocumentStartJavaScript`）、Keystore(AES/GCM) 加密的登录档案、原生登录页与工作区 WebView 容器。能力面：当前只有 `auth` 与 `accountDelete` 为真，文件 / 分享 / 剪贴板 / 通知 / 外部链接 / 深链 / 主题 / 语言仍属阶段 6。验证：iOS 全量 `swiftc -typecheck` 通过、Xcode 模拟器构建通过（`l10n.json` 已打进 App 包）；**Android 未构建验证（本机无 SDK）**，协议同意页/设置页与验证码登录待补。

- **Session Host 客户端与原生登录桥（Desktop，2026-11-17）**：新增 `protocol/host_id.go`（36 位 `host.id` = 32 位 owner uid + 4 位序号）与 `protocol/session_cred.go`（`s1.` session 凭证）；`cli/desktop-session` 以 stdout 专用换行 JSON RPC 与 Electron 主进程通信（token 只在主进程，秘密不进 argv/env/config）；`libs/host/session_config.go` 管本地 Host 档案与账户切换；`desktop/native-auth.cjs` + `native-app.cjs` 统一认证、ensure 与生命周期，`auth-store.cjs` 用 Electron `safeStorage` 按「服务器 + 账户」加密保存 token 与 Host 档案，刷新 singleflight；`desktop/remote-preload.js` 暴露统一 `window.aicHost`（普通网页不再获得任意 `local:api` 转发与 bind/unbind），原生 Session 下 Hosts 页隐藏手工绑定面板；`client-bridge/l10n.json` 成为文案单一真源；新增 `docs/development/client-bridge.md`（阶段 1-4 的统一设计）。测试：desktop node 49 项与 Go CLI 用例通过；**未做实机 Desktop 验收**，实际应用需重新构建 backend 并重启 Electron。

- **MCP 命令调用面：标量映射 + stdin 取值 + 自助参数表**：设备侧 MCP 服务命令（`<alias> <tool>`）按工具 `inputSchema` 把标量属性（string/number/integer/boolean）映射为同名 flag，复杂对象/数组仍走 `--input`；新增 `--<flag> -` 从 stdin 读该参数的值（等号形式 `--flag=-` 为字面量），长文本（代码、配置、prompt）不再需要手拼 JSON 或嵌套 shell 转义；文本工具目录直接列出每个工具的 flag 名/类型/必填/枚举，非标量属性标注 `via --input`；参数面错误（类型错、enum 越界、缺必填）退 2 且自带可映射 flag 清单与候选值。**行为变更**：空格形式 `--flag -` 的字面量 "-" 语义改为读 stdin（取字面量用 `--flag=-`）；客户端在已取到 schema 时前置校验 required/enum（此前一律交给服务端）。落点：`libs/vtools/command.go`、`docs/reference/host-vtools.md`。测试：vtools 包全绿。**需升级设备 pod 生效。**

- **iOS 三方登录与错误本地化（2026-11-17）**：iOS 壳补齐三方登录（品牌图标 + 应用内授权，`IvecAI` 内新增对应资源与 Provider 图标）；登录错误按业务码本地化，不再直接抛原始报文，底色对齐平台图标 `#f1f8ff`；回调页落在平台域名时不再过早接管会话（避免回调未落地就切走）；授权页加载失败不再白屏（Desktop 同源问题一并修）。验证：iOS 全量 `swiftc -typecheck` 与 Xcode 模拟器构建通过。**移动端不进本仓发行产物**（CI 矩阵只有 3 个 desktop + 3 个 cli），走 App Store/TestFlight 单独流程。

- **品牌名统一为 ivec ai（2026-11-18）**：应用名（商店名 = 备案名 = 软著名锚）从 `ivec AI` 改为 `ivec ai`，与官网/网页显示的 `ivec.ai` 区分开（品牌与域名走 `ivec.ai`，应用名走小写 ai）；包名 `com.ivec.ai` 不变。涉及 iOS `AppConfig`、HarmonyOS 前置说明、`APPSTORE` 上架清单（App Store Connect 占名）、签名脚本输出与 `signing.env` 示例。**不进本仓发行产物**（同上一条）。

- **平台版本门禁下限对齐 v0.11.0（2026-11-20）**：aic v0.18.3 把 `cfg.MinPodVersion` 提到 v0.11.0——低于此版的 pod 会被平台版本门禁拒绝连接（`client version … is below the minimum supported …`）。本版（v0.11.0）是接入 Session Host（36 位 `host.id` + `s1.` CONNECT envelope）与客户端宿主桥的最低要求。**设备端 pod 需升级到本版并重启。**

- **Windows 桌面包打包修复（CI）**：v0.11.0 的 CI 在 Windows runner 上失败（`desktop-windows-amd64` → 连带 `GitHub Release` job 跳过，**零产物**）。根因是 runner 环境漂移，不是代码逻辑：仓库里有**两处**用 `powershell Expand-Archive` 解压上游归档——`desktop/scripts/sync-cua.mjs`（上游 cua-driver zip）与 `desktop/scripts/sync-browser.mjs`（Chrome for Testing zip）；当前 runner 的 Microsoft.PowerShell.Archive 模块没有 `ExtractToDirectory` 的 3 参数重载（5.1 与 7 不兼容），解压中断后上层报的是 `ENOENT ... extracted\chrome-win64`（看着像目录不存在，实为解压半途失败）→ before-pack 钩子抛错、整包中止。现抽出共享模块 `desktop/scripts/extract-archive.mjs`（Windows 走系统 bsdtar `%SystemRoot%\System32\tar.exe`，其余平台 unzip / tar），两个脚本共用；复制改用 Node 的 `fs.cpSync`；全仓已无 Expand-Archive / powershell 调用。另修 `Makefile` 的 `skill-bin-%` 打包：GNU tar 把 Windows 盘符路径（`D:\…`）当远程主机（`Cannot connect to D: resolve failed`），改为在 `dist/` 内用相对路径打包。

- **发布流程：build.yml 支持手动指定版本（workflow_dispatch）**：以前只有推 tag 才会构建并发布 Release，tag 一推上去就“用掉”——CI 环境出问题时只能再吃一个补丁版本号。现 `workflow_dispatch` 增加 `version`（必填）与 `notarize`（可选）两个输入：手动触发时用输入的版本号作为构建版本与 Release tag（tag 不存在则以本次构建提交创建），Release job 不再绑死在 tag 触发；macOS 公证在手动触发时由 `notarize` 开关决定（tag 触发仍始终公证）。这样可以先手动跑一次验证各平台打包，绿了再定版号。

## v0.10.7 — 2026-11-13

- **CUA 主桌面改为 H.264 实时流（aic-skills v0.4.5 / cua 1.3.5）**：新增随包预编译的 `bin/cua_cast`，`cua` 继续负责官方 CuaDriver MCP 输入与权限，主桌面视频走 `cua_cast:view` + WebCodecs；删除应用窗口列表、截图轮询与全部旧画面 fallback。Windows 使用 DXGI `ddagrab`，默认 30fps，NVIDIA 可启用 `h264_nvenc` 超低延迟；单击与滚轮取消固定等待。PBZ 游戏实机验证延迟基本不可感知、风扇负载下降。**需升级设备 pod 以同时更新包内容和设备二进制；前端页面也随平台内建包更新。**
- **发行构建补齐 `cua_cast`**：`make skill-bin-<os>-<arch>` 现在同时构建 `browser`、`cua` 与 `cua_cast`，Desktop `resources/skill-bin` 和 CLI 的 `aic-skill-bin-*.tar.gz` 会带上视频服务，避免新 UI 因缺 `bin/cua_cast` 无法启动。
- **依赖水位**：aic-skills v0.4.4 → v0.4.5。
- **内置 cua-driver 升级到 0.47.19**：`desktop/cua.json` 的固定版本 + sha256 同步更新（darwin/win32/linux 三平台资产均取自上游 `cua-driver-rs-v0.47.19` release，sha256 与官方 `release-manifest.json` 对账一致）。上游本次把感知协议改了：`get_window_state` 默认只返回紧凑 Markdown 树（`tree_format:"markdown"`），结构化 `elements` 数组需显式请求；新增 `since` 差分读、`display_only` 实时预览、`screenshot_format:"jpeg"`；`element_token` 变为 `<snapshot_id>:N` 形式且旧 token 会被拒（`stale_element_token`）；新增 4 个工具（`run_steps` 批处理、`run_script` JS 脚本、`browser_select` 原生下拉、`get_guide` 按需指南），无工具删除。本仓无代码依赖被移除的字段，UI 使用的 `include_accessibility_tree`/`max_dimension`/`max_image_dimension`/`capture_id`/`delivery_mode`/`on_screen_only`/`prompt` 参数全部保留，`capture_id` 格式不变（坐标绑定不受影响）。bundle id 与签名主体（`com.trycua.driver` / `YCK386LBJ7`）未变，macOS 辅助功能与屏幕录制授权跨版本延续。**需重新打包桌面端生效**；macOS 上已安装的 `/Applications/CuaDriver.app` 需同步升级（`cua-driver stop` 停旧 daemon 后再换），客户端与 daemon 版本不一致会导致 MCP 代理失败。

## v0.10.6 — 2026-11-12

- **设备预装包内容更新到 aic-skills v0.4.4**：pod 启动定版把 browser/cua 刷成内嵌版本，本版内嵌内容含：browser 画面链路保连接（订阅者长时间不确认时停止喂帧但保留连接，页面补一次确认就恢复喂帧）、cua UI 改用平台公共设备选择器 `<widgets-host-connector>` 并支持复用组件已建立的工具连接、create 手册补公共组件与 `$hosts` 契约、video_studio 4K H.264 档位与舞台加载态。**设备端需升级到本版才能拿到新的 browser/cua 内容。**
- **依赖水位**：aic-skills v0.4.3 → v0.4.4；vbox v0.3.4 → v0.4.0（移除未使用的导出 API `IneffectiveRows` 并删除 shadowed 行日志，内核落地语义不变）。

## v0.10.5 — 2026-11-10

- **MCP 图片统一走执行结果 attrs（2026-11-09）**：vsh 新增 ResultAttrs 后，vtools 将所有 MCP Provider 的 ImageContent 从 stdout 脱离——单图写 `image_data`、多图写 `image_datas`，content 以 `_meta["aic.dev/image-data"]` 标记附件位置；host 透传 attrs，AI 不再收到大段 base64 文本。支持错误结果、--image-preview 后转换、总量限制与显式失败；RTC 由平台通用 execCall 回填标准 MCP 图片。无 browser/CUA 专属分支。测试：vsh commands/root（含 race）、pod vtools/execution/host 定向、aic fs/sessionctx/runtime 与 hosts/tools JS。**需同步升级 vsh、aic-pod 与平台后端；前端热更新。**

- **工具结果去冗余第二轮：输入不回显 + 正文/attrs 单写（2026-11-08，用户定）**：①fs 结果 attrs 不再回显 `path`（read/ls/rg 全删，`newResult` 改无参）——请求 tool_input 已带路径，前端文件链接一律用输入 path 构造；②图片/二进制 read 正文清空（原 `Image file: …`/`Binary file: …` 整行重写 attrs 已有的 path/mime/size），事实全在 attrs：`mime/size/dimensions`（尺寸从正文挪入）+ 图片通道 `image_path/image_data/image_compressed` 不变；③exec 结果删 `attrs.action`（工具名在 tool_call 里），转后台正文不再重复 id/日志路径（attrs `background/id/output` 已有）。落点：`libs/fsx/{result,read,image,ls,rg,write}.go`、`libs/host/engine_vsh.go`；aic 仓 tools/{exec,mem,skills,web_search,aigc} 与 page 端 {page_fs,fsops}.js 同步。测试：fsx/execution/host 定向 + aic tools 六包全绿，page_fs 29/29、runtime 153/153。**后端与设备 pod 需重启/升级；前端热更新。**

- **open 执行策略不再误拒带空格的原生命令路径**：`exec_policy: open` 恢复「除显式 deny 外全放行」语义，Windows 的 `/c/Program Files/...` 等路径不再因无法写成规则身份而被前置拒绝；deny 模式仍保持保守，显式 deny 规则不变。回归：`cfg/execrules_test.go`。
- **发行依赖对齐**：vsh 升级 v0.3.5（ResultAttrs），aic-skills 升级 v0.4.3（browser/cua 预装包与官方技能内容更新）；删除本地工作区对未发布 API 的依赖，确保 CI 可仅按已发布模块构建。

## v0.10.4 — 2026-11-07

- **asar 打包补上 `secure-origin.cjs`**：`main.js` require 了它，但 `electron-builder.yml`
  的 `files` 列表没列（新增文件时漏同步）——linux/windows 桌面包在 asar 校验步骤报
  “缺失/无法解析: /main.js → ./secure-origin.cjs”而构建失败。桌面壳把平台明文地址
  提升为安全上下文的逻辑此前根本进不了包。
- **`libs/indexer` 的 fsevents 后端只在 `darwin && cgo` 下编译**：fsevents 是 cgo 绑定，
  交叉编译 darwin（`CGO_ENABLED=0`）时整包编译不过（`undefined: EventFlags` 等），
  darwin/arm64 的 cli 与桌面构建直接失败。改为 cgo 不可用时回退 fsnotify 后端
  （`watch_fsnotify.go` 的 build tag 放宽到 `!darwin || !cgo`）。
- **`stapler validate` 遇网络抖动重试**：validate 要访问 Apple 票据服务（CloudKit），
  CI runner 偶发 “The network connection was lost”（Error 68）直接判失败。现在重试
  3 次（间隔 15s）再判定；票据已写入本地 app，失败多半是网络而非包本身。
- **indexer 测试按规范路径取索引根**：Windows 上索引根按 `protocol.NormalizeHostPath`
  规范（`C:/…` → `/c/…`），测试原先用 `filepath.ToSlash` 得到 `C:/…`，与索引内部的
  规范形式对不上——Windows 上查询全部落空、索引退化为实时遍历。测试改用与实现相同的
  规范路径。设备端 Windows pod 的索引行为因此与 macOS/Linux 对齐。

- **停止发布 macOS Intel（x64）桌面包**：GitHub 于 2026-11-02 退役 `macos-14` runner（作业在分配到 runner 前即被取消，报 “configuration 'macos-14-*-us-default' is not supported”），Intel x64 只剩付费的 larger runner label `macos-15-intel`——决定不再发布 Intel 桌包，CI 的 desktop 矩阵只剩 macOS arm64 / Windows x64 / Linux x64，Release 不再被 Intel 作业拖住。CLI 仍提供 `cli-darwin-amd64`（arm64 runner 上交叉编译的纯 Go 产物，不依赖 Intel runner）；本地 `make desktop-darwin-amd64` 仍可出 Intel 包。

## v0.10.3 — 2026-11-07

- **设备端常驻文件索引（rg 加速）**：新增 `libs/indexer` 常驻索引服务——按 `index_roots`（默认工作目录）维护文件名与内容候选索引，文件变更经 fsnotify（darwin 用平台原生 watch）增量刷新；`fsx` 的 rg 内容/文件枚举与 vsh 内建 rg 均在「可提取必选字面量」时先向索引取候选子集再逐文件真实匹配（索引不可用或未覆盖时回退实时遍历）。新增配置项 `index_roots`（设备设置面可改，目录必须存在）。测试：`libs/indexer`、`libs/fsx`、`libs/host`。**设备端需升级 pod 生效。**

- **hostfs 递归 rg 跳过无权限目录**：递归搜索遇到读目录被拒时按原生 rg 语义跳过该目录继续搜兄弟目录（此前整次搜索失败）。测试：`libs/fsx`。**设备端需升级 pod 生效。**

- **桌面壳把平台明文地址提升为安全上下文**：平台地址为明文 http 且非 loopback 时浏览器不视为安全上下文，`navigator.storage` 不可用 → page 端文件能力（fs 工具 `_host=page`、二进制上传引用、OPFS 类技能）整体失效。桌面壳在 app ready 之前用 Chromium 开关 `--unsafely-treat-insecure-origin-as-secure` 把该 origin 提升为安全上下文（开关仅进程启动期可追加，故此处同步取一次后端 `config get` 的平台地址）；运行期改地址不在启动期名单内时提示重启客户端。`AIC_TRUST_INSECURE_ORIGIN=0` 可关闭。**需重新打包桌面端生效。**

- **hostfs 保存条件统一为内容 SHA-256**：结构化 write 新增可选 `condition.hash`，仅在传哈希时流式读取当前内容并在运行时互斥内校验后原子替换；不传 hash 的写入及 AI `fs write/edit` 保持无条件覆盖。删除文件元数据 `Version`、`if_version` 与旧 `version` 写条件，AI fs 结果同步移除 FNV `v`；删除/移动/复制不再要求版本参数。单次读取和目录操作仅在内部使用不对外暴露的文件戳检测对象变化。按测试版策略不提供新旧字段兼容。**发布顺序：先部署包含新前端协议的 aic 后端与页面，再升级各设备 pod；严格 JSON 解码会拒绝新旧混用。**

- **CI 签名校验不再写死 app 名**：`.github/workflows/build.yml` 的 Verify signature 步骤写死了旧产品名 `AIC Desktop.app`，而产物早已改名 `ivec.app`（`productName` 换名时漏改 workflow）——`ls` 取不到路径 → `codesign` 报 "No such file" → macOS 作业必红，v0.10.2 的 CI 就红在这一步，Release 未生成。现按 `dist/mac*/*.app` 定位产物，取不到时直接报错并打印 dist 内容；CI 另补跑新增的 `libs/indexer` 测试。

## v0.10.2 — 2026-11-05

- **macOS 桌面壳改 Developer ID 签名 + Apple 公证**：产物从「ad-hoc 深签（用户首次打开需在隐私与安全性手动放行）」改为 Developer ID Application 签名并经 Apple 公证 + staple（正式分发的包由 CI 出）。要点：①`electron-builder.yml` 去掉写死的 `identity: null`，改置 `hardenedRuntime` + `build/entitlements.mac.plist`（Electron 必需：JIT / 未签名可执行内存 / 关闭库校验）+ `notarize: true`；②afterPack 钩子改名 `after-pack-sign.js`，按可用证书分流——有 Developer ID 身份时给 `Contents/Resources` 下的裸 Mach-O（Go 后端、agent-browser、预装包设备程序）补签（osx-sign 不签 Resources，嵌套代码未签会被公证拒），无证书时保留 ad-hoc 深签兜底；③随包携带 2025 起 Developer ID 的 **G2 签发链**证书（`desktop/build/certs/`，macOS 不预装，缺则 codesign 建不出链）；④CI 接入 G2 链导入、公证凭据（`APPLE_API_KEY`/`APPLE_API_KEY_ID`/`APPLE_API_ISSUER`）与签名/票据校验步骤。方案与风险见 `docs/development/macos-signing.md`。

- **bg kill / cancel(request_id) 不再谎报已杀**：kill 此前只发取消信号就立即回报 "killed"——执行若不理会 ctx 取消（进程内解释器类命令的经典坑），调用方会以为 CPU 已释放，实际执行仍在跑：2026-10-31 生产事故里 awk 解释器就是这样空转了 5 天（累计 119 CPU 小时）。现在 bg kill 会等执行真的停下（宽限 3s，`KillGrace`）：停了就照旧报 killed；没停就如实标 `kill-unresponsive`（`bg list` / `bg wait` 快照同步显示）并写平台告警日志，同时 `bg kill` 以非零退出码报 "ignored cancellation … it may keep consuming CPU"——不再谎称已杀。`cancel(request_id)` 接入同一宽限期检测；执行实际结束前快照保持 `running`，活跃任务不输出 `exit_code`。回归：`cmds_test.go`（尊重取消 → killed；不尊重 → kill-unresponsive + 报错 + JSON 无退出码），`engine_test.go` 覆盖宽限期快照、cancel 未响应告警和实际结束后的 killed/130。

- **坏包不再掀掉整台设备的命令面，坏配置日志限频**：`collectHostCommands` 此前把「任一技能包 manifest 坏/缺」当成整张命令注册表的致命错误——一条残留的坏包记录（包目录被删、manifest 缺失或是非法旧结构）就会让设备上所有命令（含 browser/cua 预装包）一起失联（`commands list` 返回空列表），而配置热加载每 2s 重试一次且逐次打日志，一份坏配置能刷出三万多行。现在按包隔离：坏包跳过、原因记进 `commands list`（新增 `package` 行，`state=rejected`，行名带 `package:` 前缀——包名常与命令别名同名，预装包 browser 的别名就是 browser，不加前缀同一行名会出现两次；skill_id 记在 `id` 列），其余包照常注册，新变坏的包在日志里只报一次；只有安装状态本身读不出来才是致命错误。配置热加载改为退避重试（同一份配置 30s 一次）+ 日志限频（60s 一条），坏配置不再刷屏。回归：`libs/host/command_broken_package_test.go`（坏包隔离 + 退避/限频门）。

- **文档/注释同步平台参数改名**：平台 fs/exec 的执行目标参数由 `1host` 改为 `_host`（OpenAI 兼容 function-calling 不接受以数字开头的参数名，MiniMax 会整个丢掉该属性，导致调用缺执行目标被连续拒绝）。pod 侧协议与运行时代码不受影响（目标在 aic 侧解析），仅 `protocol/subject.go` 注释与 `docs/reference/hosts-tools.md` 的示例同步。

- **设备命令面归位到通用 `commands` 命令**：pod 不再自行注册 `commands` 根命令，改为把管理处理器注入通用 vsh `commands`（`execution.PlatformDeps.CommandManagement`）：`commands`（无参）列出当前可发现的命令（平台自定义指令 + 已登记服务，与 cloud/page 同一入口、同一口径），`commands <子命令>`（list/info/add/remove/start/stop/restart/config/install/uninstall）才进入设备管理面。此前 pod 自注册 `commands`，无参输出的是别名清单，与通用发现目录不是一回事——现在两端口径统一，管理处理器自身在无参时改为打印用法（`hostCommandsHelp`）。附带：预装包定版复用首次校验所得的命令定义（`preinstallCommandPackage` 直接返回 defs），不再为派生定义 ID 二次读盘。测试：`libs/host` 的命令面用例全绿。

- **hostfs 单一执行链（JSON 入口与类型化入口共用）**：`libs/hostfs` 的 `parseArgs` → `validateArgs` → `authorizeParsed` → `executeParsed` 成为唯一业务链：JSON 入口（`Run`）只解码一次，业务校验与授权按已解析的类型化参数执行；View 的类型化调用（write/mkdir/remove/move）不再走「各自 validate + 各自 authorizeTarget」的旁路，改调同一条 `executeParsed`，校验与授权规则只存一份。授权口径不变：`mkdir -p` 的写授权仍在执行内逐层判定（先检后建、拒绝时零副作用），move/copy 对 src/dst 分别判定。测试：`libs/hostfs` 全绿（含新增 `decode_test.go`）。

- **代码精简（结构收口，无行为变更）**：对 `libs/` 做了一轮只读代码评审后，按低风险优先收了一批同构重复与死代码：①**死代码与迁移遗留壳**——`libs/host/native.go` 的 `managedGit`（全仓零调用）、`trustedSSHBinary`/`trustedGitBinary`（实现已迁 `libs/sshx`/`libs/gitx` 后留下的测试转发壳，集成测试改直调 `sshx.TrustedBinary()`/`gitx.TrustedBinary()`）；`libs/hostfs/bytes.go` 的 `AddFile`（零调用）与 `Upload`（仅测试在用，生产一律走 `UploadFor`/`AddFileFor`）——测试改直调 `UploadFor`，两个 owner==creator 退化入口不再占公共 API 面。②**配置文件写面三份同构**（`command_packages.go` 的 `persistCommandConfig`/`clearCommandPackageConfig` 与 `command_config.go` 的 `updateCommandConfig`，都是「加锁→LoadFile→改→Save→刷新内存」）收成一个 `mutateConfigFile`：这四步是「改了文件必须同时刷新运行时」的不变式，抄三遍就多三处漏改的机会。③**权限域装配样板**：`libs/host/permissions.go` 的 `compileAuth` 改表驱动（exec/fs/net/ssh 四域同构），net/ssh 两域的规则快照合成 `netLikeSnapshotLocked`——net 独有的上游代理字段仍只进 net 域，错误域顺序（exec→fs→net→ssh 取首个错误）与 fs 域的内建 deny / hard protection 段均不变。④**`libs/execution/fs_ufs.go` 内部两处重复**：`gate`/`gateResolved` 合成一个判定（只差「路径是否已解析并固定」），`sysFileInfo`/`synthFileInfo` 合成一个带 mtime 参数的合成 FileInfo（系统文件仍用固定 mtime，未落盘的缓冲文件仍用 now）。**一处可见文案变化**：`gateResolved` 的越界拒绝文案由短句 `ErrOutsideJail` 改为与 `gate` 一致的长句（带 jail 范围说明）。验证：`go build ./...` 通过；nosandbox 下 `go test ./...` 全量 14 个包全绿（含 `libs/execution`、`libs/hostfs`、`libs/host`、`libs/gitx`）。

## v0.10.1 — 2026-11-03

- **预装包默认免沙箱（Windows）**：预装包（browser/cua）随发行携带设备程序（Chrome for Testing / CuaDriver），安装即视为同意其在本机免沙箱运行——Windows 的受限令牌沙箱与它们不兼容：Chrome 需要 mojo 平台通道与 crashpad 的进程句柄权限，受限令牌下直接 FATAL（`OpenProcess: 拒绝访问`），首次调用死在 chrome profile 目录写权限上；CuaDriver 同样需要图形与驱动权限。pod 启动定版预装包时为这些命令写入默认 `no_sandbox`（config.yaml 的 `command_config` 段，键为定义身份 `skill:<包>:<命令>`），**owner 显式定过的定义不动**（yaml 里写死 `no_sandbox: false` 也不会被改回）。
- 预装包清单收敛到 `cfg.PreinstalledCommandPackages`（pod 启动定版与默认沙箱姿态共用一处事实），原先 `libs/host` 的本地副本删除。

## v0.10.0 — 2026-11-02

- **官方设备包预装：browser/cua 开箱即用（含预编译设备程序）**：pod 重新 require `aic-skills`（上次移除的是技能代码耦合，不是内容分发），启动时对两包做整目录原子定版到 `~/.aic/packages/<id>`（`libs/host/command_preinstall.go`），并从发行附带的资源目录把预编译 `bin/browser`、`bin/cua` 铺进包内——`run` 相对包根的现有解析不变，用户不再需要 `commands install` 与 Go 工具链。预装包不可 `commands install/update/uninstall`，随 pod 版本更新；`commands list` 行新增 `preinstalled` 标记。发行链：`make skill-bin-<os>-<arch>` 交叉编译设备程序并产 `aic-skill-bin-*.tar.gz`（CLI 解到可执行文件同目录），Desktop 经 `skill-bin-desktop` → extraResources `resources/skill-bin` + `main.js` 注入 `AIC_SKILL_BIN_DIR`；资源缺失时保留源码与旧构建产物，调用报明确错误，不静默。
- **manifest 解析收敛为单一权威实现**：`parseCommandManifest` 改为调用 `aic-skills/manifest`（与 aic 云端、aic-skills 契约测试同一 parser）。行为变化：pod 此前对 `ui` 段接受任意 JSON，现在与云端同契约校验（非法 UI 同样整包拒绝）；pod 仍只消费 `host`。
- **修掉 `commands add` 的假回执**：装配是批量赢者语义——撞平台命令名只进 `rejected`、被同名技能命令覆盖时连 `rejected` 都不进，但旧回执一律 `added <alias>` + exit 0（AI/owner 以为装好了，命令面里却没有）。现在结束后回查激活定义：不在 active 或激活的是别人的定义则非零退出并报原因（新增 `commandHub.rejection` 访问器）。回归：`libs/host/command_add_test.go`（含撞名、技能覆盖、正常 add）。
- **远程 URL 型命令显式拒绝 `cwd`/`env`**：远程端点没有进程，旧实现静默丢弃这两个设置；现在 `validateHostCommand` 直接报「cwd/env require a run-based command」。远程 MCP 的 header/token 注入口留待下一阶段（见 `docs/development/todo.md`）。
- **配置热加载的 options/注册表一致性**：`reloadCommandConfig` 先换 options 再重建，重建失败会留下「options 新、注册表旧」且每 2s 重试持续不一致（`commands remove --persist` 判定与 `commands config` 都作用在错对象上）。改为失败即回滚旧 options。
- **vtools 删掉无调用方的 Registry 层**：`NewRegistry/Register/Unregister/Lookup/Has/Aliases/commandFunc/RunTool` 只有本包测试在用，生产注册由 command hub 负责；保留 `MCP()`/`RunProvider()` 调用内核，包注释改为现行边界。
- **统一命令面：服务注册、设备命令与 owner 手工服务收成一条 `commands` 通道（破坏性）**：删除 `mcp` 根命令与调试直通（`libs/host/mcpcmd.go`）、`mcp.servers` 配置段、`tcp://` 端点形态与 `libs/vtools/tcp.go`，以及 `mcpx.Settings` / `Config.IsTCP` / `Config.Token` / `Config.Disabled`；服务、技能包命令与本地定义统一经 command hub（`libs/host/command_registry.go`）注册，能力面收敛为 `commands list|info|install|update|uninstall|config|add|remove|start|stop|restart`。**调用门身份变更**：服务命令的门是别名本身，不再是 `mcp.<alias>`——既有 `exec_rules` 里的 `mcp.<alias>` 行不再命中（`deny:mcp.x` 在 `exec_policy: open` 下会由「拒」变「放」，`allow:mcp.x` 在 deny 模式下会一律 126），需按别名改写。包声明面改为包根 `manifest.json` 的 `host` 段（pod 只解释 `host`，显式忽略 `ui`）；包内不得声明 `cwd` / `env` / `no_sandbox`（设备 owner 专属，经 `commands config` 授予）。
- **修掉运行期定义表的无锁读（并发致命错误）**：`commands remove` 读 `runtime` map 时未持 `rebuildMu`，与 `commands add` 的写并发时触发 Go 运行时 `concurrent map read and map write`——不可 recover，整个 pod 进程直接死。读改走加锁访问器 `commandHub.hasRuntime`，并补并发回归用例 `libs/host/command_hub_concurrency_test.go`（须带 `-race` 跑：去掉锁后 race detector 稳定报出读写竞争）。
- **修掉两处既有缺陷**：① `commands uninstall` 旧实现先删状态再清理，任一步失败即留下「状态已删、命令与常驻进程仍在」且重试无效（`not installed`）——改为无论如何重建注册表并聚合三个错误；② 技能包里 `url` 型远程 MCP 命令此前因 `mcpConfig()` 无条件带 `cwd`（技能命令恒为包目录）而被判「process settings require command」，永远注册不上——`cwd` 改到只对 `run` 型生效。
- 测试同步：被删的 `services_concurrency_test.go` / `mcp_alias_gate_test.go` 由 `command_unified_test.go` 的 `TestUnifiedAliasPermissionGate`（别名门覆盖调用/生命周期/参数表）与新增的 hub 并发用例接管。
- 文档：`README.md` / `README.en.md` 的构建段同步预装包现状——pod 内嵌 browser/cua 的包内容用于启动定版，不再是「不嵌入任何技能包」；发行包附带预编译设备程序。
- **发版链修复：`make skill-bin-*` 不再依赖同级 `../aic-skills` 目录**：预装包设备程序（browser/cua）的源码改从 go 模块解析出的目录取（`go list -m -f '{{.Dir}}' github.com/veypi/aic-skills`——CI 从 module cache 取，本地 go.work 仍指向同级目录）；原实现硬编码 `../aic-skills`，CI 只 checkout 本仓时目录不存在 → desktop 的 Build 步直接失败（v0.10.0 首次 CI 即踩中，已修）。

## v0.9.8 — 2026-11-01

- **pod 不再内置任何包的专属代码与配置（cua/blender 沦为普通第三方包，官方预装）**：
  删除 `libs/host/packs.go`（内嵌 `cli/manifest.json` 装载）、`libs/host/blender.go`
  （生命周期动词与 TCP 包装）、`libs/host/browser_stream.go`（旧 agent-browser 流
  适配）及其派生文件；`mcp.servers` 只剩所有者配置，不再合并内置默认项；vtools
  注册层去掉 manifest 流/内置包维度。cua 改由包内启动器定位官方驱动，blender 的
  `doctor/launch/install` 改为包内 MCP 工具（均在 aic-skills 仓，与 browser 同形态）。
  pod 对 aic-skills 的代码依赖随之移除。
- **文档同步到「技能包即普通包」形态**：`AGENTS.md`（不再 embed 技能、不再有内置包特例）、
  `README.md` / `README.en.md`（browser/cua 改为 `commands install` 装包；构建节不再提
  aic-skills embed）、`docs/guides/release.md`（产物表与运行依赖章节重写，删除已删的
  `TestUpstreamMCPThroughExec` 验证命令）、`docs/reference/host-vtools.md`（`Streamer`
  示例标签改为宿主自登记口径）、`docs/development/unified-commands.md`（设计稿标记为已落地）、
  `docs/development/todo.md`（新增「技能包设备维度落地后的收尾」：Desktop 打包的 Chrome
  与包内 `AIC_BROWSER_PATH` 的接线、设备侧构建流程、前端默认通道标签）。
- **Desktop 注入的 Chrome 路径改为可执行文件（`AIC_BROWSER_PATH`）**：此前注入的是目录型
  `AIC_BROWSER_BUNDLE_DIR` / `AIC_AGENT_BROWSER_BUNDLE_DIR`，而包内 browser 服务只认文件型
  `AIC_BROWSER_PATH`（兼容 `AGENT_BROWSER_EXECUTABLE_PATH`）——桌面版随包 Chrome 因此找不到。
  现在 `desktop/main.js` 直接注入可执行文件路径（`AIC_BROWSER_PATH` / `AIC_AGENT_BROWSER_PATH`），
  平台文件名差异收敛到 `desktop/runtime-paths.cjs`（与打包前同步/校验 `scripts/sync-browser.mjs`
  同一事实源）；desktop 测试补 `runtime-paths.test.cjs`。

- **命令字节流中继写超时即断流**：流的维护归 pod——设备侧不读（进程卡死或不再
  消费）时写超时（30s）就关掉这条流，设备侧摘掉订阅者，页面重新活跃时自己新建
  流。不再出现「页面已经关了、流还在挂、设备还在推帧」的僵尸订阅者。

## v0.9.7 — 2026-10-28

- **pack manifest 流声明接入真实 RTC 路由**：`stream.channel` 经
  `RegisterWithStream` / `RegisterCustomWithStream` 与服务命令原子登记，不再由 host
  另行硬编码 browser 标签；Provider 自带的另一通道不会在显式 manifest 接线时泄露。
  除 browser 的 Pod 内置适配器外，声明流的服务必须真实实现 `vtools.Streamer`；非法/
  冲突标签显式拒绝，所有者覆盖不继承内置流，禁用、删除、换型、换址与换通道同步摘除
  旧路由。新增 `aic-tools` 保留校验、UTF-8/长度/空白与控制字符校验及确定性冲突测试。
- **服务变更完整串行化**：`configureMCP` 从目标配置读取到 manager/owner/registry
  切换完成，与运行期 `mcp add/remove` 共用 `registrationMu`，消除 add 被旧快照误删、
  remove 被旧快照复活的逻辑竞态；新增三组完整事务边界回归。
- **验证**：`GOWORK=off go build ./...`、`GOWORK=off go test ./...`、
  `go test -race ./libs/vtools ./libs/host`、`go test ./libs/rtc ./protocol`、Desktop
  21 项 JS 测试、前端 BrowserStream/Viewer 14 项测试全绿。mbp v0.9.6-dirty 运行实例
  的 browser manifest 通道、真实画面与人工操作验收通过。
- **发行文档收口**：`docs/guides/release.md` 重写——技能内容由 **aic-skills** 单一维护
  （aic 负责云端发布与内建定版，aic-pod 经同一份 Go embed 消费设备侧 `cli/` 清单与程序源码）；
  Pod 不只是原生 exec/fs 与 MCP manager，还包含 vtools 服务注册（MCP/TCP）、内置服务清单
  与 RTC 流装配。新增「内置服务与运行依赖」「技能内容的两个版本面与两条生效链」两节——
  **模块版本**（aic-skills `VERSION` / tag，供 Go `require` 消费）与**技能版本**（各包
  `SKILL.md` frontmatter，进入 `skills.builtin` 指纹）不是一回事，版本不要在本文复制、
  统一查 aic-skills README 的版本表；内容面与设备程序面各有自己的生效链（后者必须先发布
  aic-skills 模块、再升 aic-pod 的 `require` 并重建重启）。验证命令改为以 `GOWORK=off`
  为主——本地根 `go.work` 会用兄弟目录掩盖依赖差，不能代替发行验证。README / README.en
  的服务命令示例改用正式调用形态（`<alias> <tool>`，`mcp tools/describe/call` 仅作调试直通）。
  **文档变更，无运行时行为变化。**

## v0.9.6 — 2026-10-27

- **桌面打包白名单补齐新模块（CI check-asar 修复）**：`main.js` 拆出的
  `backend.cjs` / `platform-hosts.cjs` / `settings-protocol.cjs` 未加入
  `desktop/electron-builder.yml` 的 `files`，asar 里缺失 → 主进程启动即崩。
  v0.9.5 四个桌面目标在 `check-asar` 全部报「缺失/无法解析: /main.js → ./backend.cjs
  等」；现逐个补入白名单（沿用显式清单，不改通配，避免把 `*.test.cjs` 打进包）。

## v0.9.5 — 2026-10-27

- **依赖对齐到同批发布版本（CI/发行构建修复）**：go.mod `vsh` v0.3.2→**v0.3.3**
  （`AllowExec` / `FileCommandResolver`，v0.9.4 代码已在用）、`vbox` v0.3.3→**v0.3.4**
  （`NetRuleSet.UpstreamProxy`）、`aic-skills` v0.2.1→**v0.3.1**（browser 工具面
  `core,tabs,mobile,state`）、`vigo` v0.8.1→**v0.8.2**。此前 go.mod 停在旧版：本地
  go.work 用兄弟目录能构建，CI 按已发布模块解析会缺新 API。`desktop/package-lock.json`
  版本号同步（v0.9.4 漏改）。验证：`GOWORK=off go mod tidy && go build ./...` 通过；
  CI 子集 `go test ./protocol ./libs/fsx ./libs/execution ./libs/hostfs ./cfg` 全绿。
  依赖内容即 v0.9.4 开发时实际使用的代码，无新增行为变化。

## v0.9.4 — 2026-10-27

- **统一文档架构**：根目录只留 README / README.en / CHANGELOG / AGENTS；`TODO.md` → `docs/development/todo.md`（基线数据同迁 `development/baselines/`），`docs/design.md` → `docs/architecture/overview.md`，`host_sandbox.md` / `hosts-tools.md` / `host-vtools.md` → `docs/reference/`（`host_sandbox` 更名 `host-sandbox`），`browser.md` / `managed-git.md` / `managed-ssh.md` / `release-architecture.md`（更名 `release.md`）→ `docs/guides/`；新增 [docs/index.md](docs/index.md) 文档地图，README / AGENTS / desktop README 与代码注释中的 `docs/...` 指针同轮更新。**纯文档调整，无运行时行为变化。**
- **统一命令策略与 darwin 出站代理**：注册、内建、MCP 与原生文件命令共用 vsh
  `exec_policy`；FS/NET 规则按 level + 原表序消费。新增 `net_upstream_proxy`，由 Pod
  显式下发到 vbox net 快照及 netKey；darwin deny 姿态的非 loopback 连接可使用内建
  HTTP/SOCKS5 代理，open 与 nosandbox 不创建代理，不继承宿主 ambient proxy。

- **平台恢复后自动进入，不再必须重启桌宠态（2026-10-26）**：`desktop/main.js` 启动链原本只探测一次平台，`probeRoot` 失败即停在 loading 页，**之后没有任何复查**——平台事后恢复、甚至 Cmd+R（只重载静态 `loading.html`）都无效，只能重启应用。现在：① 不可达 → 进入等待态，按 10s→20s→30s 退避复查 `{host}/root.html`，可达即 `loadMain`（host/home_path 每轮现取，期间在设置窗改地址也会被带上）；② 菜单/快捷键「重新加载」在等待态 = 立即复查一次；③ `platformView` 主框架 `did-fail-load`（排除 -3 主动打断）→ 回落 loading 页并恢复复查，避免停在 Chromium 错误页。**桌面壳重建/重启后生效。**

## v0.9.3 — 2026-10-25

（本节收下原先散记在两处「未发布」的已发布条目：cloud 装配归还 aic、依赖升级 vsh v0.3.2、桌宠路由白名单，以及 sessions / send_user / blender / vtools 等 10-16～10-22 期间的变更。）

- **cloud 文件系统构造与路径策略移出 execution（2026-10-25，用户定）**：删除 `CloudFSConfig` / `NewCloudFS` / `CloudMemPrefixes` 与 `CloudPathPolicy`，保留共享 `UFSAdapter` / `ApplyAlias`；cloud 装配归 AIC `tools/exec/cloudfs.go`，cloud 调用路径策略归 `tools/fs/cloudpath.go`。pod 测试改用本地 `cloudFSTestConfig` helper，继续覆盖共享适配器。验证：`go build ./...`；`go test ./libs/execution` 全绿。**无运行时行为变化。**

- **cloud 专属命令移出 execution（2026-10-25，用户定）**：`PlatformDeps` 删除 `Sessions` / `ListHosts` / `SendUser` 字段，`RegisterPlatformCommands` 只保留通用命令 `commands` / `bg` / `grant` / `ssh` 族 / `pull` / `push`。`sessions`、`list_hosts`、`send_user` 的注册与命令解析由 aic 在 `execution.NewEngine` 返回后通过 `Registry()` 自行注册（`aic/tools/exec/internal/cloudcmd`）。`libs/host/engine_vsh.go` 的注释同步。验证：`go test ./libs/execution/...` 全绿；`libs/host` 既有 SSH/MCP/RTC 环境性失败与本次无关。**无运行时行为变化。**

- **依赖升级 + 内建 mv 权限档修复（2026-10-24）**：`veypi/vsh` v0.3.1→**v0.3.2**（身份键 UID/EUID 导出到命令可见环境：此前内建拿不到真实身份会回落虚拟身份 1000，在真实属主非 1000 的设备上（macOS 桌面用户 uid=501）按 POSIX 权限档判定会落 group 档而非属主档，把属主可写的目录误判为不可写——症状：0755 目录里内建 `mv` 报 `Permission denied`，同目录原生 `/bin/mv` 正常）。新增回归用例 `libs/host/builtin_rename_test.go`（0755 目录内建 mv 必须成功）。
- **桌宠路由白名单同步（2026-10-24）**：`desktop/main.js` 进入桌宠的白名单从旧 `/a/{aid}/pet` 改为 `/agents/{aid}/pet`，与平台前端路由 `/agents/:agent_id/pet` 对齐；非法页面仍回落 `/pet`。**重建 Desktop 壳后生效。**

- **`sessions` 平台命令注册位（2026-10-22）**：`PlatformDeps` 新增 `Sessions commands.CommandFunc`——平台侧只提供执行面（命令函数由 aic 注入，查询/派生逻辑在 aic 的 `libs/sessionkit`），非 nil 才注册 `sessions`，host/page 传 nil 即不注册（与其余平台命令同一约定）。只读命令，不改 pod 端行为。

- **send_user 支持附件与指定 channel（破坏性，2026-10-19）**：`PlatformDeps.SendUser` 签名扩为 `func(ctx, sessionKey, message string, files []string, channelID string) error`；`send_user` 命令新增 `--file/-f <路径>`（可重复，云空间绝对路径）与 `--channel <id>`，仅附件无文本合法。此前模型调 `send_user --file x y` 会被当纯文本原样发出（4000 微信实测踩坑）。aic 侧接线（engine_cloud → gateway.SendUser）同步更新。

- **blender 工具面跟到 addon 0.3.0（2026-10-16）**：`blender --help` 的工具清单补 `render`（渲一帧 PNG 落盘，支持临时机位/引擎/采样/裁剪面并渲完还原）与 `execute_code --file` 提示，细节指向 aic-skills 手册。addon 与手册本体在 aic-skills 仓（blender 0.2.1→0.3.0），pod 经内嵌包分发，**需重建 pod 才生效**。

- **blender launch 就绪探测补 token（2026-10-16 真机验收修复）**：launch 拉起 GUI 后轮询 ping 的 probe 漏了 `vtools.WithToken`——addon 已强制认证首行，裸连接只会拿到 `auth failed`，于是冷启动必然等满超时并报「addon 未就绪」（实测 addon ~1s 就通了，紧接着 `blender doctor` L3 ✓）。probe 改带 token；等待上限提为 `blenderReadyTimeout = 60s`（实测冷启动到握手 ~1s，余量留给首次启动/磁盘冷缓存），超时文案补「先 `blender doctor` 复查」指引。

- **四次评审修复·第四批（2026-10-16）**：`mcp add/remove` 同步刷新内存配置（`ownerConfigured` 判定源）——原只落盘不刷新，同进程内 add 了内置同名覆盖项后 remove 被误判「内置服务不可移除」。

- **vtools/tcp v1 增可选认证握手（2026-10-16 安全修复）**：协议规范化（docs/host-vtools.md §1.1）——服务端可要求连接首行为 `{"auth":"<token>"}`，验证通过回 `{"ok":true}`，失败回 `{"ok":false}` 并断连；要求认证的服务端对首行非 auth 的连接一律拒绝（挡住浏览器页面发往 localhost 的 HTTP/WebSocket 报文）。`vtools.NewTCP` 增 `WithToken`；`mcpx.Config` 增 `token` 字段（仅 tcp 形态），`mcp add --tcp` 支持 `--token`。**blender addon 自此强制握手**：token 取 env `AIC_BLENDER_TOKEN`（launch 透传）→ `$HOME/.aic/blender/bridge_token`（0600，O_EXCL 先建者赢，pod 与 addon 共读）——修复回环无认证暴露 `execute_code`（进程内任意 Python）的缺口。配套 addon 重写见 aic-skills 仓。

- **四次评审修复·第二批（2026-10-16 交叉 review）**：RTC 流发送锁改 per-label（原全局 streamSend 单锁下，一个拥塞通道可把其余流通道阻塞到 30s 超时）；`blenderProvider` 地址改构造时钉死（原 `Addr()` 每次现算读 env，与 `sync.Once` 钉在首次调用的真实拨号地址可能不一致；AIC_BLENDER_PORT 改动自此明确需重启 pod，帮助文案已注明）；`mcp list` 补曝光配置里 `disabled: true` 的 TCP 条目（原既不 registered 也不 rejected，禁用状态完全不可见）。

- **四次评审修复·第一批（2026-10-16 交叉 review）**：`TestManagedGitDeniedWithoutGrant` 适配 ssh 内建放行（改用非内建主机 gitlab.com 验拒绝路径），新增 `TestManagedGitBuiltinDeniedByOwnerRule`（所有者 `deny:github.com:22` 压过内建）；vtools 命令面区分裸 flag 与显式 `--flag=`——string 参数的空串终于能传入（原两者同映射 `raw==""`，空串永远被拒）；`registerBuiltinPacks` 改单包失败记日志跳过（原 return err → initErr，内嵌包撞名/坏清单会打挂整机），alias 排序注册消除 map 迭代序不确定性；`mcp` 帮助与 `docs/host-vtools.md` 补「内置含 blender」与「手改 config.yaml 需重启 pod」。

- **三次评审修复（2026-10-16 交叉 review 收口）**：服务 alias 命名空间收口——登记失败（撞平台命令名/地址无效）不再只进日志：`mcp list` 以 `state=rejected` + 原因曝光，`mcp remove` 可摘除该记录；`vtools.Gate` 的会话键改由 `Options.SessionOf` 注入（host 传 `execution.SessionFromContext`），去掉 vtools→execution 的反向依赖；换型/换址判定改按 `vtools.AddrProvider` 接口，`blenderProvider`（TCP 后端包装）不再被误判成非 TCP 服务；契约同步 `docs/host-vtools.md`。

- **二次评审修复（2026-10-16 交叉 review）**：装配顺序对调——平台命令先于服务登记占位（原顺序下 config.yaml 里服务 alias 撞平台命令名会在平台命令注册处炸 initErr，整机 Connect 失败离线）；`vtools.Gate` 增显式 session 参数——流通道开门传 `caller.Origin`（原用 peer ctx 取会话恒为空串，锁死设备 `exec_policy: deny` 下实时画面被开门误拒、relay 内的正确复查无机会执行）；`registerService` 补 TCP↔MCP 换型重登记（原漏判 TCP→MCP，旧 TCP provider 钉旧地址继续服务）并返回 error（`mcp add` 报错透出真实原因）；`RegisterStream` 换标签先摘旧映射；`RegisterCustom` 断言 `cmd.Name() == alias`；`--image-preview` 支持性检查前移到调用前（不支持的 Provider 不再先真跑工具）；`mcp add --tcp/--url` 拒收静默丢弃的 `--cwd/--env`；`mcp list` kind 按 provider 实际类型标注；`StreamHandler` 条目判空加固。

- **评审修复（2026-10-16 code review）**：`vtools.TCPProvider` 连接代际竞态——`fail` 改 `failConn` 身份校验，Close/断线后旧 readLoop 的迟到收尾不再误杀重拨的新连接，Close 自身使在途请求立即失败（原只能等 ctx 超时）；vtools 登记表 stream channel 标签撞名即拒（原静默覆盖，且 Unregister 会误删他人映射）；技能包版本目录「取最新」改自然序（字典序下 Blender 4.10 < 4.2 会选错）；`mcpx.ErrUnknownService` 哨兵错误替代字符串匹配；`mcp add --tcp` 拒收无效的 `--idle`；工具参数表标注被命令面保留字（--json/--input/--image-preview/--help）遮蔽的同名参数。

- **ssh 域内建放行 `github.com:22`**（2026-10-16）：git over ssh 是最高频托管 ssh 目标，不再要求每会话 `grant ssh github.com:22`。内建行排在快照表尾（temp grant → cfg 规则 → 内建 → policy 默认），首命中语义下所有者 `deny:github.com:22` 配置行仍可压过它。与 net 域内建 `localhost:*` 同一机制（`libs/host/permissions.go`）。

- **vtools：通用工具服务注册（2026-10-16；设计 docs/host-vtools.md）**：MCP 只是一种协议。任何协议适配成 `libs/vtools.Provider`（Tools/Call）后注册为 vsh 根命令——`<alias> <tool> [--flag value]... [--input JSON|-] [--json]`（标量 schema 自动映射同名 flag；无参=工具目录；`<tool> --help`=按 inputSchema 渲染参数表）。`mcp` 命令退化为管理面（`list/add/remove/start/stop/restart` + `tools/describe/call/read` 调试直通）：add/remove 走 exec 规则门 `grant cmd mcp`，`--persist` 写 config.yaml。`libs/mcpx` Manager 增 `Add/Remove/Status` 与 reap 周期动态重算；`libs/vtools` 含 MCP 适配器与 TCP 样例协议（vtools/tcp v1 行分隔 JSON，配置形态 `url: tcp://host:port`）。可选 `Streamer` 接口 = RTC 流通道泛化（`rtc.Config.Browser` 字段改为 `Streams func(label)` 按 DataChannel 标签现查登记表；原 browserChannel 泛化为 stream.go 的 streamChannel，多流通道并存）。vsh `commands.Registry` 新增 `Unregister`。前端 `BrowserStream` 通道标签参数化（options.channel，默认 `aic-browser`）。

- **技能包 cli/ 维度（内置服务数据化）**：browser/cua/blender 的默认服务项不再硬编码于 Go——aic-skills 对应包的 `cli/manifest.json` 声明（kind/别名/程序解析/stream 通道；blender 另带私有扩展 verbs 生命周期动词），pod 经 aicskills embed 装载（`libs/host/packs.go`；`mcp_builtin.go` 删除）。**新增内置 blender 服务**：`blender` vsh 命令直连 GUI Blender（addon 说 vtools/tcp v1，源码在 aic-skills/blender/cli/）——生命周期动词 `doctor/launch/install` + 分级报错（blender_not_installed → blender_not_running → addon_not_connected，附安装指引）+ 五工具（ping/get_scene_info/get_object_info/execute_code/get_viewport_screenshot）。调用门 exec 规则 `mcp.blender`；doctor 只读免门。内置服务不可 `mcp remove`（禁用走配置 disabled:true）。

- **managed git（A-MVP，2026-10-11；设计见 docs/managed-git.md）**：host 的 `git` 命令中，ssh 传输类子命令（clone/fetch/pull/push/ls-remote，remote 为 ssh 形态）由 pod 侧 NoSandbox 执行，ssh 私钥与 `~/.ssh` 始终留在沙箱外；日常 git 不再需要 `grant fs ~/.ssh` 或 nosandbox。授权复用 ssh 域（`grant ssh host:port`，与 managed ssh 同一审批）。一次性 GIT_SSH wrapper 丢弃 git 推导的全部 ssh 实参并钉回授权目标（`url.insteadOf`/`core.sshCommand` 无法改变拨号目标）；只信任系统 `/usr/bin/git`；`core.hooksPath=/dev/null`、`GIT_TERMINAL_PROMPT=0`、最小环境。选项白名单 fail-closed（拒绝 `-c/--config`、`--upload-pack/--receive-pack/--exec`、`--template`、push 的 `-f/--mirror/+refspec`、`--all/--multiple/--recurse-submodules`、`--edit`）。`git pull` 等缺省 remote 先按分支配置解析后显式传入，保证授权的 host 即拨号的 host。https/本地路径/Windows 本期交还原生路径。测试：`gitcmd_test.go`、`git_test.go` 单元全绿；`git_integration_test.go`（loopback sshd）需在非受限环境重跑。

- **凭证上线形态只发前 3 段 JWT（2026-10-12 review 收口）**：`ParseDeviceCredential` 新增 `AuthToken`（前 3 段）；NATS CONNECT token 与 pull/push 的 HTTP Bearer 改用它——服务端 `SplitCredential` 本就忽略第 4 段，`client_secret`（HKDF 根）自此不出设备，恢复 e1. 体系「密钥永不传输」的性质。

- **设备凭证迁进 vbase 静态秘钥 + pull/push 取代 NATS fetch（device-key-migration，2026-10-12；breaking：需在平台设备页重新绑定）**：
  config `key` 改存复合凭证 `<host_id>.<vbase 四段 credential>`（平台创建/重置设备时下发，仅显示一次；`aic bind` 做形态校验 fail fast）。
  - **连接**：NATS CONNECT token 不再每次现签（e1. HMAC proof/nonce/时钟窗全删）——TokenHandler 直发四段 credential；撤销/换代由平台删行/reset 即时生效（重连即拒）。时钟同步保留（信封 deadline 换算仍用）。
  - **K_tool/RTC 不变**：HKDF 根从 config 第 3 段 secret 改为凭证第 4 段 client_secret（`DeriveKTool` 公式锁定不变；`DeriveKeys` 三向派生与 K_connect/K_server 删除）。`ParseDeviceCredential` 本地解码 JWT payload 取 uid/ver（不验签——篡改过不了平台认证）。
  - **pull/push 新命令**（`libs/host/pullpush.go`）：设备 ↔ 平台云盘走 `/fs/cloud` HTTP 面——`pull <云端路径> [本地路径]`（文件流式落盘覆盖写；目录一次 `?depth=5` 递归列表 + 逐文件 GET）；`push <本地路径> <云端路径>`（目录 v1 拒绝，先打包）。Bearer 由 pod 进程注入不进沙箱 env；非 loopback 的 http:// 拒绝发凭证；exec 规则门 `pull`/`push`（默认开，`grant cmd` 可收）。落盘/读取经 inv.FS（jail/规则表生效）。**host 端 `skill` 命令与 NATS fetch 分块通道删除**（包装载改用 `pull /skills/{id}/history/{v}.zip`；cloud 端 skill 命令不变）。
  - 测试：`protocol` 复合凭证解析矩阵 + K_tool 向量锁定；`libs/host/pullpush_test.go` httptest 回放（流式/覆盖/目录递归/目录拒绝/Bearer 注入/明文护栏/exec 规则门）；cli bind 形态校验。platform 侧配套见 aic CHANGELOG（callout/范围门/版本门禁挪 caps）。**生效需重建 pod 并重新绑定设备凭证。**

- **curl 大文件下载改为流式落盘，响应上限交配置（2026-10-12，依赖 vsh 侧未发布改动）**：
  此前设备端 NetClient 固定 64 MiB 响应上限，且 `curl -o` 先把整份响应缓冲进内存再单次写盘
  ——超过 64 MiB 的下载直接失败，内存占用又随文件大小线性涨。现在：①`NetClientConfig.MaxResponseBytes`
  改为纯配置项，`<= 0` = 不限制（设备端缺省即不限制，内存路径与流式路径同口径），只有
  使用方显式设限才生效（cloud 侧设 `64 << 20`）；②`curl -o` 走 `req.Sink` 逐块落盘
  （响应体不驻留内存），失败（含 `-f` 与中途配额拒绝）删半截文件。配额语义随之更紧：
  云端 QuotaFS 现在在跨线的那一块被拒时中断下载（此前单次整写可一次跨过配额，overshoot
  上限 = 响应上限）。测试：`netclient_stream_test.go`（流式投递、缺省下 70 MiB 流式下载
  成功、显式上限跨线中止）；`TestQuotaBypassCurlDownload` 改为流式口径（首块跨线计入
  用量后中止、不留半截文件、后续写锁死）。生效需重建 pod（vsh 改动一并构建）。

## v0.9.2 — 2026-10-19

- **发布说明（2026-10-19）**：破坏性版本，与 aic **v0.17.0** 同批发（服务端 `cfg.MinPodVersion` 已提到 v0.9.2，低于此版会被 caps 门禁拒服务）。
  - **设备凭证迁进 vbase 静态秘钥（破坏性）**：认证根 = vbase `auth_keys`（kind=`aic:device`，复合凭据 `<host_id>.<四段 credential>`），旧 secret 无法迁移——**每台设备都要在平台设备页重新创建/重置凭证，把新复合凭据写进 pod 配置**；NATS fetch 通道同时退役，改走 pull/push。
  - **`send_user` 支持附件与指定 channel（破坏性）**：`PlatformDeps.SendUser` 签名扩为 `(ctx, sessionKey, message, files []string, channelID string) error`，新增 `--file/-f`（可重复）与 `--channel`。
  - **依赖升级（CI 无 go.work，按已发布模块解析）**：`veypi/vsh` v0.3.0→**v0.3.1**（`network.Request.Insecure` / curl `-k` 等）、`veypi/vbox` v0.3.1→**v0.3.3**（`CheckNetPolicy`/`ParseNetRule`/`NetRule.ToolOnly`，net 规则内核可执行性分类）、`veypi/vigo` v0.7.7→**v0.8.1**。
  - 发版要求：必须推 tag **v0.9.2**（二进制版本由 `git describe` 注入，无 tag 会报 v0.9.1 被服务端拒）。

## v0.9.1 — 2026-10-10

- **可写根的沙箱授权失败降级为逐根（Windows，2026-10-10，依赖 vbox v0.3.1）**：起因是
  会话内 `grant fs C:\models\llama` 把该目录加进沙箱可写根，而它属主是
  `BUILTIN\Administrators`、当前用户只有 `Authenticated Users:(M)`（Modify 不含
  WRITE_DAC），能力 SID 的 ACE 写不上去——原先 vbox 的 `planConfined` 把任一可写根授权
  失败当成致命错误返回，于是**每一次 spawn 外部进程**都失败（builtin 命令不受影响：
  它们不 spawn），且错误只说 `sandbox: grant workspace <dir>`，看不出是哪一环。vbox
  v0.3.1 改为逐根降级：授不上的根在沙箱内只读（失败方向恒为更严）+ 每目录一条
  `write-root unavailable in sandbox` 日志，其余可写根与 exec 照常；deny ACE、令牌、
  私有临时目录的失败仍 fatal。本仓配套三处可发现性：①`grant fs` 在授权那一刻用新增的
  `vbox.CheckFSGrantTarget(abs)` 探测（`READ_CONTROL|WRITE_DAC` 试开对象，无副作用），
  授不上时回执追加警告——**只警告不拒绝**：授权本身仍然有效（进程内 fs 工具用宿主令牌
  写，不需要 WRITE_DAC），且探测失败也可能是“目录尚未创建”的合法授权；警告带原因与
  处置（`icacls /setowner` 优先，明确不建议给 Authenticated Users 完全控制）。
  ②`grant status` 对这类 rw 行标注 `[沙箱内不可写: …]`（口径与 vbox 的可写根派生一致：
  剥 `/**`、跳通配；同一路径只探测一次，且探测在权限读锁之外、单次上限 32 条——每次探测
  要开一次对象句柄，不可达的网络路径会阻塞到 SMB 超时，不该按在读锁里、也不该拖住命令）。③`docs/host_sandbox.md` §4 记录该方向例外。
  测试：`TestGrantFSResultSandboxWarning`、`TestGrantFSProbeFailureKeepsGrant`、
  `TestPermsGrantStatusMarksUngrantableWriteRoot`；vbox 侧用例见其 CHANGELOG。
  平台面：`CheckFSGrantTarget` 在 darwin/linux 恒 nil（unix 在挂载/profile 层落实可写根，
  不存在“能不能授上”这一前置条件；已知不对称见 vbox 函数注释）。生效需重建设备 pod。

- **桌面端退出前把 cookie 刷到盘（2026-10-10）**：Chromium 对 cookie 是批量延迟写盘，进程在
  写盘前被强杀时，最近一次刷新（平台每次刷新都轮换 refresh token）的 `Set-Cookie` 会丢——
  下次启动拿旧 token 去刷新，服务端只能判重放。`desktop/main.js` 的 `before-quit` 改为
  `session.defaultSession.cookies.flushStore()` 落盘后再退出（上限 1.5s，失败/超时也照常退出，
  不阻塞关窗）；强杀（SIGKILL/任务管理器）拦不住，只能减少面。平台侧配套见 vbase v1.6.0
  （上一代 jti 在当代被使用前仍可换发）。

## v0.9.0 — 2026-10-08

本版包含 v0.8.5 之后（含 v0.8.5 本身——其标签从未推送、GitHub 无对应 Release）的全部变更；
破坏性条目见下（四仓架构精简、vsh/MCP 执行边界收敛、exec 日志惰性落盘）。

- **cloud 合成身份文件与规则表动态行拒绝原因（2026-10-08）**：①`UFSAdapterConfig.SysFiles` /
  `CloudFSConfig.SysFiles`（绝对路径 → 内容）是 jail 与规则表之外的**唯一显式读例外**：命中路径的
  `Open`/`OpenFile`（非写意图）/`Stat`/`Lstat`/`Realpath` 由本层合成内容作答（不落 backing、不落盘、
  固定 mtime），写仍走 gate 硬拒。用途：内建命令的身份解析（`ls -l` 的用户/组名、`~user` 展开）按
  设计会读 `/etc/passwd`、`/etc/group`——此前每次都产生一条越界拒绝回显（噪声、用户可见）且身份
  永远解析不出来；虚拟计算机的身份属平台，内容由 aic 侧 `fs.CloudSysFiles(uid)` 合成（见 aic 仓
  CHANGELOG）。②规则表拒绝文案接 `vbox.Decision.Reason`（动态行 `Rule.Resolve` 的判定理由）：
  `ruleDeniedText` 有 Reason 用 Reason、无则沿用「越界硬拒绝；如需访问请 grant fs …」——公开包
  （发布物、grant 不可授）与本人私有包（写需 grant）的指引不再混为一谈。依赖 vbox v0.3.0
  （动态行 + OS 沙箱计划拒启动态行）。测试：`TestCloudFSSysFilesReadOnly`、
  `TestCloudFSDynamicRuleReason`。
- **MCP 服务空闲有效期（`mcp.servers.<alias>.idle_timeout`，2026-10-08）**：`mcpx.Config` 新增可选 `idle_timeout`（Go duration，如 `30m`；空 = 随 Pod 常驻，非法或非正值在启动校验时报错并 fail-closed）。`mcpx.Manager` 新增空闲回收：只对配置了有效期的服务生效，扫描周期 = 最短有效期/4（0.25s..30s）；最后一次使用（取到连接**或**在途请求结束）后超过有效期无调用则取消该实例（先从表里摘除，期间新调用直接建新连接），下次调用重新懒启动；在途请求算活跃，长调用不被从中间砍断；回收与 Close/Restart 一样是控制行为，连接结束/退出码不进故障日志（记一条 `idle timeout reached` 生命周期日志）。`Manager.Touch(name)` 供不经过 MCP session 的持用方续期。**内置 browser/CUA 默认 `30m`**（`host.DefaultIdleTimeout`）；所有者的同名配置仍整体替换默认项（含该有效期）。内置 browser 的 MCP 前端退出不会结束上游 daemon，故 host 通过新增 `Options.Expired` 钩子在空闲回收后调上游 `agent-browser close --all` 关掉自己的 daemon（受管浏览器随之关闭；所有者覆盖的 browser 项自管 daemon，Pod 不代管）；UI 实时画面挂载期间按分钟 `Touch`（画面通道只转发上游 WebSocket，不刷新会被误回收）。测试：空闲回收换新进程、在途长调用存活、Touch 续期、非法 idle_timeout 拒绝；`docs/hosts-tools.md` / `design.md` / `release-architecture.md` 同步。生效需重启设备。
- **exec 日志惰性落盘（破坏性契约收敛，2026-10-07 用户裁定）**：stdout/stderr 日志不再随执行预建空文件——新增 `libs/execution/spill.go` 的 `LogSpiller`（内存缓冲 ≤ 引擎采集上限 8 MiB/1 MiB，溢出或强制才建文件，Write/Spill/Close 并发安全）；仅截断（NATS 行预览 1000/100 行或引擎采集超限）或执行晚于响应（转后台/RTC 等待超时/断连保留/容量取消）才落盘。**attrs 的 `output`/`error_output` 仅在文件存在时出现（有路径 ⟺ 有更多内容）**；同步完成且未截断的执行不产生文件、不挂日志键（本机历史 49.2% 的日志文件是空文件、stderr 97.4% 为空）。引擎采集截断未落盘 = 明确报错（tee 在采集截断后仍写 writer，文件恒全量）。同时删除 FS 写审计（`ExecResult.Writes` 与 stderr 日志审计行）——审计留痕在原始 tool message。契约同步：`docs/nats.md`（aic 仓）、工具描述、hosts-tools §3.1/§3.2 注释。测试：spill_test 六例（小输出不触盘/溢出全量/强制续写/Close 后补建/并发竞争/失败粘性），unified_test 小输出无文件 + 行截断落盘断言；生效需重启设备。

- **README 拆语言 + 新增 AGENTS.md（文档，2026-10-07）**：`README.md` 保持中文（仓库主入口），
  英文版移入 `README.en.md`（两份顶部互相引用、内容同步，仓库内无旧节名引用）；
  新增 `AGENTS.md` 收纳 AI/贡献者向内容：仓库地图、构建与验证口径、不变量（沙箱 fail-closed、
  `nosandbox` 单独审批、三域判定式、不监听本地端口、协议版本面与 `protocol/tool` 动作面、
  版本号唯一来源 `cfg/config.go`、browser/cua 透传上游）与文档语言约定。`docs/*.md` 仍为
  中文规范文档。
- **fs edit/write 结构化返回与失败诊断（pod 侧，2026-10-07）**：`libs/fsx` 的 write/edit 结果 Content 改为 JSON 文档——成功极简（write `{ok,lines,bytes,v}` / edit `{ok,applied,v}`，不回显请求侧已知的 path）、失败详尽（`{ok:false,applied,errors:[{i,reason,matches?,nearest?,hint?}]}`）；edit 级失败（not-found/ambiguous/empty-oldText/identical-old-new）不再走 error 通道，全失败不写盘。新增 `edit_diagnose.go`（ambiguous 给全部命中行号；not-found 给近似定位：归一化子串命中 kind=normalized + 行级 bigram Dice kind=similar，阈值 0.6，>1MB 文件或 <8 字节短锚跳过；归一化管线移植自 vsh codingtools edit_diff.go，只服务诊断、不参与改写）、`contentVersion`（FNV-1a 64 内容版本，为并发校验铺垫）、首个 fsx 测试 `write_test.go`。三端同步见 aic 仓 CHANGELOG「未发布」同名条目（page_fs.js JS 等价实现 + 工具描述）。
- **fs 报错可定位性与归类收敛 + Windows 盘符形路径修复（2026-10-07）**：①报错回显调用者路径——hostfs `fileView` 的 Stat/Open/ReadDir/WriteFile/Create/MkdirAll/RemoveAll/Rename 用 `echoPath` 把 os.Root 的根内相对名（`internal: fs read: statat fsedit-nope: …`）改写为调用者传入的绝对路径（配套 vigo `contrib/ufs/local.go` 同样回显）。②`libs/fsx` 新增 `fsOpErr`（文案与旧 `fsErr(action,"%s",err)` 逐字一致、但保留错误链），28 处 FS 操作错误站点迁移；新增 `libs/host/fs_error.go` 的 `fsFault`：ENOENT→not_found、EACCES/EPERM→permission_denied、其余 PathError→filesystem_error（此前一律上报 internal），`handleFS` 接线。③`fsx.Env.Resolve` 拆出 `resolve(p, windows)`：Windows 下先按 `protocol.NormalizeHostPath` 收口盘符形（`C:`/`C:/…`/`C:\…`/`/C:/…`）为规范形 `/c/…`——此前盘符形被当相对名拼到 Workdir 下，切段残留 `C:` 段 → `invalid_argument: Invalid path segment`（win 实测 `fs ls C:/Users/v`）。测试：`TestEnvResolveWindowsDrivePath`、`TestFSOpErrMatchesErrText`、hostfs `TestViewErrorsEchoCallerPath`、host `TestFSFault*`；darwin/linux/windows 三平台 build OK。**生效需重启设备 aic-pod（Desktop 壳随 `make backend-bin` 重建）。**

- **四仓架构精简（pod 侧批次 1b/2a/2b/6 + review 收敛，破坏性，2026-10-06）**：删除随功能增长形成的多余架构层，能力与权限语义不变（发版自 v0.8.5 进位 minor）。
  - **protocol 合包（批次 2a）**：libs/proto 与 protocol 四子包收为单一 `protocol` 包；**hostfs View 解除内部 JSON 回环（批次 2b）**。
  - **唯一运行权限状态 permissionState（批次 6 §4，破坏性）**：FS/net/SSH/cmd 四域一份编译基表 + 会话 temp 授权单锁快照；`fsauth`/`netauth`/`policy` 包删除，settings 并入 cfg。cfg.Global 只是启动参数——设置不再热重载，改动重启生效（导出 API `host.ApplyConfig`、`Client.Reconfigure` 删除）；permanent grant 候选完整编译校验 → 原子保存 → 原子发布；启动配置无效时工具面 fail-closed（四域快照自身 fail-closed，不再依赖入口各自查 err()）。
  - **一次执行一条运行记录（批次 6 §5）**：execution 任务表唯一登记，host 前台登记表/track/watcher/预建句柄/BindCancel 删除，cancel/bg kill/断连同表裁决。
  - **RTC peer 自持认证租约（批次 6 §6，破坏性）**：`hostauth` 包删除，租约/指纹/leaseUntil 存 peer，Service 只留票据消费缓存。
  - **命令准入域分离（语义变化，明写）**：exec 规则门不再覆盖全部注册命令——原生命令与 `mcp.<alias>` 走 exec 域，ssh/scp/sftp 只走 ssh 域（`exec_policy: deny` 不再封住它们），grant 只走审批边界，bg/commands 无门。
  - **时钟与回归修复**：RTC 票据时效与 peer.created 接平台校准时钟（未认证窗口混钟回归）；RTC 租约锁竞态与票据消费原子化；grantCmd 去重；vsh 基础环境注入设备真实 UID/GID（修复 700 目录 cd 被拒）；hostfs 新建文件/目录默认 0644/0755（对齐 umask-022）。
  - **review 收敛（2026-10-06）**：任务表 requestID 撞键不再静默覆盖——旧运行改挂影子键保住取消可达性（CancelConnection 全表遍历仍可命中），主键归新运行并记日志；RTC renew 拒绝已关闭 peer（不再消费续租票据）、close 清租约。

- **设备端图片预览与 RTC 输出完整性（2026-10-05）**：`mcp call` 新增显式 `--image-preview WIDTHxHEIGHT`，成功 image 内容在输出前等比缩放并转为最多 600 KiB 的 JPEG，保留上游结构化捕获元数据及图片 annotations/_meta，记录原图与预览尺寸；CUA 使用 1280×720，普通调用默认透传，转换失败不重跑工具。RTC 前台完成输出从本次执行自有日志有界补全截断流，超限或读取失败明确报错并保留日志元数据；引擎 8 MiB 采集、NATS 预览、RTC 工具与 Browser 流的 16 MiB 上限保持不变。补充缩图、元数据保留、单次执行、日志补全和传输回归；前端与内置技能需同步更新。

- **RTC 工具大响应分块（2026-10-05）**：`aic-tools` 的大 JSON 响应使用长度头与 16 KiB 二进制片段，完整响应上限 16 MiB，可传输 CUA 截图；按整包互斥避免并发片段交错，超限返回错误，发送失败主动关闭连接。补充真实 RTC 并发大响应、超限与 race 验证；前端需同步更新。

- **cloud fs 放宽 jail 根的元数据读（2026-10-05）**：`libs/execution/fs_ufs.go` 的 `gateMeta` 在「jail 根祖先」之外补放行 jail 根本身——vsh 对 lstat 语义（`ls <dir>` / `stat <dir>` 无尾斜杠）会 Realpath 其父目录做符号链接解析，`ls /skills/{id}` 的父正是 jail 根 `/skills`，此前按规则表 deny 致整条命令失败。jail 根是收容边界，元数据可遍历属正确语义；列目录/读内容仍走 `gate` 严格判定（`ReadDir("/skills")` 不放行，避免泄露他人私有包）。测试：`TestCloudFSJailRootMetadataTraversable`。
- **vsh/MCP 执行边界收敛：skillrun 与 uiscript 删除（破坏性，2026-10-05）**：①设备不再有 skill 包机制——`libs/skillrun`（provider 注册 / cli manifest / 包下载安装 / service 生命周期）、`libs/uiscript`、`protocol/hosts_tools` 全删，pod 不再依赖 aic-skills；技能是云端静态内容，CLI/脚本原生执行，有状态软件改由独立 MCP 服务提供。②新增 `libs/mcpx`（官方 MCP Go SDK v1.7.0）：stdio/HTTP 连接、懒启动与 session 复用、进程由 vbox 托管；`cfg.Options` 增 `mcp.servers`（command/url/cwd/env/disabled/no_sandbox），内置 browser/CUA 默认项可被显式配置整体替换。③新增 `mcp` vsh command（`libs/host/mcp.go`：tools/describe/call/read，门为 exec 规则 `mcp.<alias>`；JSON 参数经 stdin，`--json` 输出完整结果，工具失败非零退出）。④协议升版 `hosts_nats/3`、`hosts_rtc/3`（DataChannel `aic-tools`），新增传输无关的 `protocol/tool` 请求契约（Request{protocol,request_id,action,exec|fs|cancel_id}），exec 只传完整脚本、原生 fs 经同一 action 面。⑤browser 改由 Pod 启动官方 `agent-browser mcp --tools core,tabs` 0.38.2（不再 Go 自管 Chrome/CDP），CUA 同改官方 `cua-driver mcp`；UI 实时画面经同 peer 的 `aic-browser` 通道双向转发上游 WebSocket（`libs/host/browser_stream.go`，Pod 只分片、不解析工具）；image_data 编解码回到 `libs/imageutil`（不再引 aic-skills sdk）。⑥构建与分发：Makefile/CLI 直接用 `go build`（去掉 cmd/build overlay），Desktop 新增 agent-browser 运行时同步与打包 extraResources（`desktop/agent-browser.json` + `sync-agent-browser.mjs`），cua 许可证随上游发行包复制（删仓库固定副本 `desktop/cua-LICENSE.md`），browser/CUA 运行依赖由 Desktop 分发或 CLI 用户按技能说明安装。⑦文档：hosts-tools.md / design.md / hosts-vsh-redesign.md / release-architecture.md / README 重写为现行边界。
- **skill-packages 迁出至 aic-skills 专仓（破坏性）**：官方 skill 包源码（browser/cua/hello 整包）与 provider 依赖的契约包（protocol/skillproc、protocol/ui、libs/cliargs）移入 aic-skills 仓（Go module，`sdk/go` 自包含、不反向依赖 pod）；skillrun/uiscript 改 import github.com/veypi/aic-skills（go.mod replace ../aic-skills，go.work 接线）；libs/fsx/image.go 保留 pod 侧（read 管线），provider 侧副本在 sdk/go/fsx。Makefile browser-zip/cua-bin 与 desktop 打包链路（before-pack/electron-builder/check-asar）路径改道 ../aic-skills。
- **三仓评审清理**：① libs/fsx 的 image_data 编解码/600KB 阈值/viewable 格式判定改引 aic-skills `sdk/go/fsx` 单一实现（read 管线保留 imageResult 形态；三处逐字重复消除）；② 残留指针：Makefile「skillpackages embed 输入」注释、docs/design.md 的 skill-packages 路径、go.mod 失效文档指针（vsh/docs/design.md）；③ CI `go test ./protocol/ui`（包已迁 sdk/go/ui）改 `go test ./libs/uiscript`。
- **核心命令集扩展（cloud 与设备一致）**：`libs/execution` 的 `NewRegistry()` 在 vsh 默认 registry 之上再注册 `awk` 与 `html-to-markdown`（此前只有 `jq`），两端命令面一致；`go.mod` 新增两个 contrib 模块的 require + `replace`（`../vsh/contrib/...`），vsh 依赖经 MVS 提升到 v0.2.0。设备侧 `Discoverable` 增加 `html-to-markdown`（`jq`/`awk` 属通用命令，不在 `commands` 展示面重复列出）；`docs/hosts-tools.md` 补命令面说明。
- **修复：协议合包残留让 `go mod tidy` 长期失败**：`libs/hostfs/native_move_other.go` 仍 import 已删除的 `libs/proto` 时代包 `protocol/fs`——该文件构建约束是 `!linux && !darwin && !windows`，所以 `go build` 一直不报错、而 tidy（扫全平台）必失败；改为 `protocol.FSFail` 后 freebsd 交叉编译通过、tidy 恢复（顺带把 require 归位到直接依赖块）。几处指向已删模块/文档的注释同步修正。

## v0.8.5 — 2026-10-01（未发布：标签未推送，内容并入 v0.9.0）

- **hosts-vsh-redesign 落地（阶段 1-7，破坏性）**：exec 只接收完整 vsh 脚本；browser/cua/bg/grant 为 vsh 指令；协议升 hosts_tools/2 + hosts_nats/2 + hosts_rtc/2（无旧协议兼容入口）；审批事实收敛为布尔 grant_approved（数字等级删除）；规则表三域有序表 + vbox first-wins matcher；execwait 统一外层（前台等待/超时转后台/双流日志）；vcore 与旧 wire 面物理删除。契约 docs/hosts-vsh-redesign.md + docs/hosts-tools.md。
- **Windows 虚拟根语义（F7 解除）**：vbox canonical 全局统一 /c/ 规范形（废除 C:/ 盘符形）+ 引擎装配 hostCanonical——win exec 建会话被拒问题消除。2026-09-29 win 实测：建会话/写工作区/管道/重定向/jq/变量/127/规则门（/c/ 形报错 + grant 引导）/builtin deny/native curl.exe/bg/grant status 全通。
- **vbox 阶段二（exec_procs 物理迁移）**：沙箱 OS 落地（sandbox_*.go：seatbelt/bwrap/受限令牌）与进程托管（Manager/RunProcess/Spawn）迁入 vbox 仓，libs/exec_procs 删除；darwin 沙箱输入从 legacy 表切换为 fsauth.Snapshot 的 vbox first-wins 快照——seatbelt 改**逆序**输出（SBPL 后规则胜等价映射；裸模式输出 subpath 形态），行序回归测试重写（vbox sandbox_policy_darwin_test）；DeniedError 归 vbox（proto 为别名，拒绝语义跨包同链识别）；沙箱可写根（公共区/缓存目录）改经 vbox hooks 注入。
- **linux/windows 内核行序映射（W3）**：实例化 deny 目标按 vbox 快照（first-wins）求值后落措施——linux bwrap 终局 ro/rw 洞按序 --ro-bind/--bind 回补（含嵌套洞字面前缀回补，cfg 覆盖 builtin deny 在内核真实生效）；windows 终局 rw 目标跳过 deny ACE（ro/deny 仍落，嵌套洞仅工具层生效）；Caps.OrderedFSRules linux 翻 true。
- **工作区元数据保护收敛为内置 ro 行 + darwin/windows 修复（2026-10-01）**：vbox 沙箱层的 `.git` 写保护专路（`protectedMetadataNames` + git 参数豁免 + 平台特判）删除——保护改由 pod 在原生沙箱快照注入内置 ro 行（`fsauth.SnapshotForNative`：`<workDir>/.git`、`<workDir>/.aws` 存在才下发；本次命令 basename 为 git/git.exe 时豁免），插在 builtin deny 之后、便利根之前（cfg/temp 可覆盖、便利根不可压），进程内 Snapshot 不注入（保护面=原生沙箱子进程）。新增 `.aws` 保护（凭证助手可执行，理由同 codex 1d804e91b）。顺带修复两处既有缺陷：darwin Seatbelt ro 行只渲染读允许、可写根内 ro 洞的写被宽写放行盖掉（现 ro 行显式下沉写拒）；windows ro 行 ACE 从未落地（策略层 `/c/` 规范形路径无法用于 ACL 边界、被"对象不可读→跳过"吞掉；现经 `pathsToOS` 转换后实际生效）。测试：`fsauth.TestSnapshotForNativeWorkspaceMetadata`、vbox `TestWindowsSandboxRoRowProtectsWorkspaceMetadata`（win 实机）与 darwin 行序回归。
- **执行可靠性修复 + 配额/稳定性基线（M6，2026-09-30）**：① ExecHandle 取消竞态——`Cancel` 先于 `BindCancel` 请求不丢失（接入层预建句柄与 execwait 绑墙钟之间的竞态窗；绑定即补触发，`libs/vsh/engine.go`；测试 `TestExecHandleCancelBeforeBind/AfterBind`）；② NetClient 大响应读体中断修复（F11）——`round` 的 `defer cancel()` 在 `Do` 返回即取消请求 ctx，大于 transport 首包缓冲（~16KB）的响应体读取必败 `context canceled`（cloud curl 大下载全挂）；cancel 改随响应体生命周期（读毕/关闭后调用），复现 64KB 必现 → 修后 256KB 通过；③ 配额绕过三路径实测（`TestQuotaBypass*`）：重定向追加超限即 exit=1 配额报错锁死、tar 解包 8KiB 配额中止于 3/8 成员、curl -o 跨线写计入用量后锁死；④ 稳定性基线 `TestEngineStability500`：n=500 P50=0.92ms / P95=1.31ms / max=2.14ms，goroutine Δ0、FD Δ0。配套 vsh 仓 runner.go 重定向 Close 错误传播（F12）；验收明细 vsh/docs/todo.md §M6。
- 清理：死代码 StubDirFor/PinStubs 删除（进程级 .vsh-host/bin 是记录在案的设计偏差）。

## v0.8.4 — 2026-09-23

- **find 跳过隐藏条目**：fs find 不再匹配点开头条目、也不再递归进入（此前 `.git` 等内容会出现在前端文件选择器的搜索结果里）——与 `list`（`hidden` 缺省 false）、`rg` 及 cloud/page 搜索的缺省口径一致；`copy/remove/move` 的递归不受影响（隐藏内容照常搬运/删除）。测试：`TestFindSkipsHiddenEntries`。
- **read 数值参数回退语义（§4.2，行为变更）**：fs read 的 offset/limit 越界/非法不再返回 `state=error`——就近回退为有界窗口、说明写入 `attrs.note`（弱模型「越界-报错-纠偏」一轮往返的成本高于宽容回退）。规则：`offset>total` → 文件尾窗口（后 100 行，`readTailLines`）；`offset<1` → 文件头窗口（前 100 行，`truncated`+`hint` 可继续翻页）；`limit<1` → 按缺省 1000 执行；空文件（0 行）→ 空正文 + note（此前 offset=1 读空文件也报错）。note 文案例：`offset 195 exceeds 194 lines; returned lines 95-194`、`offset 0 must be >= 1; returned lines 1-100`、`limit 0 must be >= 1; used the default limit (1000)`。覆盖整读与 >8MB 流式双路径——流式尾窗口在总行数已知后二次扫描（免常驻尾环缓冲）；顺带把两处「512KB 预算」陈旧注释改正为实值 128KB。测试：一致性向量 `testdata/vectors/fs_read.json` 三例改期望 + `TestReadFallback` 新用例（头/尾窗口、limit 缺省、空文件、offset==total 边界）。page 端（aic 仓 `ui/assets/libs/page_fs.js`）同语义同步。
- **目录列举容忍不可 stat 的子项（修复 Windows 文件窗口打不开）**：`list` 逐条 `dir.Lstat` 失败即整体报错——Windows 上系统联结（`C:\Users\All Users`/`Default User`、用户配置目录里的 `Application Data`、`Local Settings` 等旧版兼容联结）与独占文件（`pagefile.sys`、`hiberfil.sys`、`NTUSER.DAT`、`ntuser.dat.LOG*`）可枚举但拒绝打开，于是 `C:\`、`C:\Users`、`C:\Users\<user>`、`C:\Windows`（`CSC`）等目录一列就 permission_denied/filesystem_error，前端文件窗口/Picker 直接打不开（vcore 视图不逐条 stat，平台/AI 路径正常）。现回退目录扫描自带元数据（Windows 由目录枚举缓存提供，无需再访问条目），连它都不可得才跳过该条；读侧遍历（find/search）对子项取信息失败一律跳过（此前只放过 permission_denied，`NTUSER.DAT` 这类 filesystem_error 会让从 `C:\` 起搜的 find 整单失败），写侧（copy/remove/move）保持严格。测试：`TestWindowsListToleratesUnstatableChildren`、`TestFindToleratesUnreadableChildren`。
- **Windows 隐藏属性与目录联结口径（Explorer 同款）**：`list`/`find` 缺省跳过 HIDDEN 属性条目（与点开头同口径，`hidden:true` 仍可显示）——此前 `My Music`、`NTUSER.DAT`、`pagefile.sys`、`System Volume Information` 等系统条目会出现在缺省列表；「指向目录的 reparse」（junction/目录符号链接）改按 directory 归类——此前 Go 对 surrogate 型 reparse 不设目录位（ModeIrregular），前端将其显示成伪文件（文件图标、无下钻箭头）。测试：`TestWindowsListSkipsHiddenAttributeEntries`、`TestWindowsListClassifiesDirectoryLinksAsDirectories`。
- **修复跨机时效校验的时钟容差（exec「unauthorized ... validity window」）**：设备端 `hosts_nats.Verify` 的窗口判定此前零余量——平台签发 `AuthorizationUntil=now+30min`，对时校准误差一旦落在负侧（毫秒级即可）就把整段会话的请求全部拒掉（实测 win 本机时钟比平台快 55.4s，靠对时补偿；重启/重对后 3ms 差异即从全拒变全通）；且 `Deadline=now+timeout`（平台 timeout 上限 10min）撞上设备 5min 上限，所有 timeout>5min 的调用（如 curl 600s）必然被拒（实测同一 curl：120s 通过、400s 立即 unauthorized）。现窗口判定加 `clockSlack=2min` 容差、Deadline 上限提到 15min（覆盖平台最长等待）。测试：`TestVerifyClockSlackToleratesCalibrationError`。（平台侧未动，设备端重建即生效。）
- **修复管道流 EOF 语义（curl/ssh/scp 短输出「执行永不完成」）**：`spawnBody.Read` 在流已 EOF 后把 `Wait()` 的 nil 当错误返回（`(0, nil)`）——`io.Copy` 遇到 (0, nil) 会无限空转，于是 curl 无 `-o` 路径（嗅探窗先把短体吃到 EOF，其后 io.Copy 再读）任务体永不返回：执行条目长期 `running`（`bg_list` 可见），回包被拖到请求 wait 到期（win/macOS 均复现：timeout≤120s 尚有余量、timeout≥5min 时平台先超时 →「device request failed (effects may have occurred): context deadline exceeded」，而执行其实已完成、日志完整）。现 EOF 后持续返回 `io.EOF`（退出错误仅首读上报）。测试：`TestSpawnBodyEOFAfterSniffTerminatesCopy`（修复前以 `Read after EOF returned (0, nil): io.Copy spins forever` 失败）。
- **沙箱 deny 实例化共享一趟遍历（修复 win 端每条命令多付 ~17s）**：`denyCoverAll` 此前对每条含 `**` 的 deny 模式各走一趟递归枚举——内置 ~11 条 `**` 模式（`**/.env`、`**/id_rsa*`、`**/.ssh/**` 等）都在 `$HOME` 上各走一趟（win 实测一趟家目录枚举 1.9-2.6s），于是每次沙箱 exec 多付 ~17s（实测同一命令：沙箱 16.92s / 免沙箱 1.29s）。现按 walk 根（`denyWalkRoot`）分组共享遍历：同一快照下目标集合与逐模式遍历一致（文件逐条产出；目录命中即整棵子树覆盖、不再下探，子孙目标仍由 `pruneCoverTargets` 按父目标收敛），每调用只付一趟枚举；win 与 linux（bwrap 同一 `denyCoverAll`）同步受益。目录访问预算（`denyWalkMaxDirs`）改按共享遍历计：超限仍整体不可实例化（fail-closed）；命中剪枝使访问量低于逐模式旧实现。测试：`TestDenyWalkAllSharedTraversal`。
- **沙箱 deny 提速：实例化缓存 + codex 式持久 ACE + 阶段计时打点（win 沙箱每条命令 5.2s → 预期 ~0.3s）**：共享遍历（上一条）后每调用仍付一趟 `$HOME` 递归枚举（win 实测 ~1.9s，占沙箱命令 5.2s 的最大单项）。新增 `denyCoverAllCached`（生产路径：windows `ensureDenyACEs`、linux `planConfined`）：同一 deny 模式集在 `denyCoverCacheTTL`（默认 30s）内复用实例化结果——窗口内新建的匹配对象在下次重算前不会被打 deny ACE / 覆盖挂载（语义取舍，2026-09-23 已确认）；不可实例化与超预算错误一并缓存（确定性判定，fail-closed 不变）；测试径仍走 `denyCoverAll` 原始路径（与文件系统实时对齐）。缓存后实测剩余开销全在 deny ACE 的施加/撤销：79 个目标逐个 Get/SetNamedSecurityInfo 约 16ms，施加与撤销各 ~1.3s。现改为 **codex windows-sandbox-rs 同款的持久 ACE 模型**（参考 `codex-rs/windows-sandbox-rs`，2026-09-23）：稳定 deny SID（能力 SID 确定性派生，跨调用/重启不变）+ ACE 一旦打上就保留（不再按进程撤销——codex 理由：后代可能比 launcher 活得久；残留 ACE 只对稳定 SID 生效，宿主机其他进程不受影响）+ 幂等 ensure（先读校验、有则跳过：codex `add_deny_write_ace` 同款）；到期对账靠状态文件 `{UserConfigDir}/aic/sandbox/deny_acl_state.json`（新目标补打、旧目标撤销、实例化重算时既有目标并行校验——对象删除重建会丢 ACE）。稳态调用零 ACL 读写（缓存命中 + 状态差集），最坏一次命令只付一趟遍历。同时给沙箱与 exec 各阶段加时间戳日志（`Manager.SetLogf` 注入，pod 侧接 host 的 `OnLog`，未注入则全链静默）：deny 实例化（缓存命中/遍历耗时）、deny 对账（desired/checked/added/stale/cached/took）、windows plan 全阶段（validate/deny/ws-grant/tmp/token/job/total）与 spawn 耗时。测试：`TestDenyCoverAllCached`（TTL 内命中旧快照、过期重算、模式集变化即重算）、`TestWindowsDenyWriteACEAndCleanup`（ACE 持久保留 + 幂等不重复）、`TestWindowsDenyStaleRevocation`（目标集变化时旧目标对账撤销）。

## v0.8.3 — 2026-09-23

- **修复 Windows live source 失效漏检（CI desktop-windows）**：文件被替换后，旧读句柄仍能继续读取——`version()` 在 Windows 由创建时间/属性构成（不随替换变化），unix 依靠 ctime（unlink 递增）失效。read 的 verify 补 `os.SameFile` 路径-句柄同对象校验：替换/删除即 `source_changed`，三平台同口径。

## v0.8.2 — 2026-09-23

- **修复 desktop 打包（v0.8.1 CI：desktop 全平台失败）**：连接状态新增模块 `host-state.cjs` 未列入 electron-builder `files`，check-asar 校验「缺失/无法解析」——已补进打包清单。
- **修复 Windows 原生用例**：`TestWindowsRenameUsesPinnedParentsAndNoReplace` 在持有目录持久句柄时改名父目录与 Windows 共享语义冲突（共享冲突拒绝，等价平台级钉住）——用例接受两种平台行为，语义注释随动。
- 依赖：vigo v0.7.6、vhtml v0.11.3（生态基线同步）。

## v0.8.1 — 2026-09-23

- **修复 v0.8.0 发版构建（CI 全挂）**：`cfg` 依赖 vigo 新版 `flags` 四层解析 API（`SetDefaults` / `ConfigIssue` / `LoadCfg` 返回值），此前 go.mod 仍指 `vigo v0.7.5`——本地 `go.work` 工作区掩盖了差异，CI（无工作区、按已发布版本解析）编译失败。依赖升 `vigo v0.7.6`（44af2d0 四层解析、eb5b976 子命令 flag 继承）后重新发版；两版功能面一致，v0.8.0 因构建失败无 Release 产出。

## v0.8.0 — 2026-09-23

- **执行策略有序规则表化（破坏性；aic/docs/permission_rules.md M2）**：fs/net/ssh 三域从「deny/allow 两表 + policy 姿态」改为**每域一张有序规则表**——行首效果前缀、按书写顺序逐条匹配、**最后命中者胜**，全表未命中走 `*_policy` 兜底。配置键替换：`fs_deny/fs_allow → fs_rules`（`deny:` 读写双拒 / `ro:` 读开放写拒（从上方 deny 行开读洞）/ `rw:` 读写）；`net_deny/net_allow → net_rules`，ssh 域同（`allow:`/`deny:` + host[:port]）；exec 域保持三键（下一批）。语义变化：**builtin 凭证 deny 不再是特权层**——cfg 行与 permanent grant 后置可合法覆盖（机器是用户的）；唯一硬底线 = session 层（temp grant/审批）不得放宽表判定的 deny 终局；内建便利根（workDir/临时/公共/缓存/会话区）不入表，仅在 resolve≠deny 时授写（便利不压 deny 天然保持）。**全域模式禁写**（加载/保存即报错）：放行类禁字面全域/家目录根/整盘根（`rw:**`、`rw:~`、`rw:C:/` 报错指向 `fs_policy`），deny 禁字面全域；net/ssh 通配 host 保持不可表达。**旧键处理**：废弃键（`fs_deny` 等）直接失效、不做迁移；**保存路径不以配置内容为门**——任何保存都落盘，旧键随重写自然清除（表单校验只拦本次提交的值，不拦文件里已有的内容）。
- **grant 适配规则表**：`--temp` 对 deny 终局目标拒批（错误文案改为规则表口径）；`--permanent` 把 `rw:`/`allow:` 行追加到 `<域>_rules` 表尾（幂等归一保留，无独立 grants 键），覆盖 deny 行合法并在响应注明「overrides the deny outcome from rule #N」（fsauth/netauth 新增 `LastDenyRow`）；fs grant 目标过全域校验（`exec grant fs /` 直接报错，`policy.ValidateFSGrantTarget`）。
- **沙箱名单同源派生保持**：`DenyPatterns`/`WriteRootsFor`/`WritePatternsFor` 改从规则表派生（deny 行模式、rw 行裸模式根、rw 行通配），exec_procs 接口不变；`fsauth.Rules()` 导出有序表快照供 M3 行序映射与 explain。M3 前内核不表达 deny 行内的 ro/rw 洞（fail-closed，仅工具层放行，permission_rules.md §5 口径）。
- **M3-darwin 行序沙箱映射**：seatbelt profile 改按 fs 规则表序逐行输出 allow/deny（SBPL 后规则胜，2026-09-23 探针复核）——cfg / permanent grant 的后置 ro/rw 行可覆盖其上 builtin deny，洞在内核真实生效（此前 fail-closed 仅工具层放行）；deny/allow 行均带 network-outbound (remote unix) 形态，AF_UNIX socket 覆盖与文件路径同口径（docker socket 经 permanent grant 可在沙箱内直连）。linux/windows 的「先求值后落措施」待做（M3 其余部分）。
- **桌面端连接状态真实化（修复「重连假成功」）**：后端在连接成功 / 断开 / 认证失败 / 退避重试失败时原子写 `{UserConfigDir}/aic/state.json`（pid 供桌面核对子进程）；设置窗状态栏三态（已连接 / 未连接+原因 / 重试中），重连与保存后等待真实连接结果再报，认证失败给出「去目标平台重新获取 key」指路。此前「子进程存活 + key 非空」即显示已连接——换平台未换 key 时 NATS `Authorization Violation` 被后台静默重试，桌面假报成功（2026-09-23）。
- 验证：`go build ./...` + 交叉编译（linux/windows）+ windows `go vet`；`go test` 全仓绿（host 3 例 `.env` 向量为环境性 EPERM，nosandbox 全绿——恰为 builtin deny `**/.env` 内核生效的活体验证）。

- **fs 权限模型重构（破坏性）**：`fs_deny` 改为读写双拒（恒优先，审批/临时 grant 均不可绕过）；`fs_allow` 只授予写，读默认开放（除 deny），废除 `ro:` 只读前缀（配置含 `ro:` 直接报错）；`fs_policy` 收窄为写方向（deny=仅写白名单，open=写除 deny 外全放）。删除读放行名单与系统 CA/运行库读根（`fsauth.ReadPatternsFor`/`RuntimeReadRoots`/`SystemCAReadPatterns`、`StartOptions.ReadPaths`）；判定改为 `deny → 0/0；写白名单/open → 1/2；其余 → 1/0`（此前未命中即 0/0）。
- **三平台沙箱同步（破坏性）**：macOS Seatbelt 不再输出 `(deny file-read*)` 与读放行（写方向仍先全关再按白名单放行，deny 读写双拒 + unix socket 出站拒）；Linux bwrap 改为整机 `--ro-bind / /` 读视图 + 写白名单绑定，deny 以覆盖挂载落地（目录 tmpfs / 文件与 socket 以 `/dev/null` 覆盖），形态不可实例化的 deny 与可写 glob 在启动前拒绝（含 `**` 递归枚举预算与父目录剪枝）；Windows 受限令牌新增 per-call deny ACE（随机 SID 加入 restricting list + 目标对象完全拒绝 ACE + 进程结束后撤销），并放开携带 deny 原生调用（写全放与网络规则仍拒绝）。
- 验证：`go build ./...` + 交叉编译（linux/windows）+ windows `go vet`；`go test ./cfg ./libs/policy ./libs/fsauth ./libs/netauth ./libs/vcore ./libs/exec_procs ./libs/host`（host 仅剩 3 例 `.env` 环境性 EPERM，nosandbox 全绿）；`AIC_SANDBOX_PROBE=1 go test ./libs/exec_procs -run '^TestHostPolicy'` 四项全过（需 nosandbox）；aic `node --test` 338 例全绿。
- fs 工具错误文案拆分（`libs/vcore`）：deny 命中（读 0 级）→ 「is in the fs_deny list and cannot be granted（remove the deny through local management）」，不再提示无效的 grant；白名单外写（写 0 级）与等级不足保留 grant/审批提示（新增 `env_test.go` 锁定两档）。

- **去本地管理 API（破坏性）**：本机不再监听任何端口、不再有校验码（code）。设置面 = `config.yaml`：CLI 用 `aic config get|set`（JSON 走 stdin/stdout）与 `aic bind|unbind`（凭证走 stdin）读写；删除 `api/` 包（10 端点 + CORS + code 校验）、`ui/` 壳页装配、`AIC_PORT_FILE` 启动握手、`cfg.Code/Port` 与 `HostsURL`；`aic` 主命令只启动 host 会话，不再打印 management 链接。新增 `settings` 包承接原 get/set 逻辑（只落盘，生效由调用方重启进程完成）。
- **桌面前端设置窗改单文件静态页（破坏性）**：`desktop/settings-ui/settings.html`（无框架、无构建；`app://aic` 自定义协议 + settings-preload 设置桥 + 跟随系统主题）替代 vhtml 壳页与 `AIC_PORT_FILE` 握手；`local:api` 由转发本地 HTTP 改为主进程本地实现（spawn `aic-backend config|bind|unbind` 子命令 / 读 `aic.log` 尾 / 起停后端子进程）；保存·绑定·解绑后自动重启后端子进程生效；删除 localCode/localPort 握手与相关旧用例。
- 平台侧配套（aic 仓）：清浏览器插件时代遗留——`local_handler.js` 插件通道、hosts 页 `isExtension` 判定与插件文案全部移除（插件早已不存在），本机通道只剩桌面端注入。
- 修复 browser 上传暂存文件过早删除，文件保留至页面关闭并限制数量/总字节；`page.wait hidden` 不再将多个匹配误判为隐藏。CDP 事件积压优先丢弃旧帧/遥测，帧 ACK 独立发送，生命周期事件保序。
- 修复 CUA stdio 写堵塞导致取消/关闭挂起；NATS 重连时停止旧心跳并同步连接访问，避免心跳累积和连接竞争。
- 桌面包固定 Chrome for Testing 版本与四目标架构 SHA-256，构建时自动同步完整资源，仅打包当前架构，打包后校验缺失/错版资源，移除旧 browser JS 目录的打包入口。
- 文件权限测试不再依赖 `/var/tmp` 可写，补齐单文件授权写入与 mkdir 符号链接越根回归；清理过时的 allow 覆盖 deny 注释和死代码，不改变权限规则。
- 修复坏授权配置被静默清空或回退为 open：保留非法规则，解析失败的授权字段显示错误标记；设备工具暂停调用，本地设置仍可打开并显式修复。无关设置保存不以内容为门（任何保存都落盘，坏内容以 INVALID 标记留在文件里，可见可修）；环境变量/flag 中的错误授权也必须显式修正。
- 补齐 Windows hostfs 原生实现，恢复统一文件服务及 AI read/write/edit/rg/cp/mv/curl -o：读文件拒绝 reparse point，移动基于固定父目录句柄并支持原子禁止覆盖；条件新建不依赖硬链接，写入返回版本在关闭写句柄后保持稳定。文件与配置回归测试纳入 Windows 构建流程。
- 修复 fs 写便利逻辑把写授权放大到已存在祖先的 bug：write/curl -o/writebin/cp/mv 补父目录与 mkdir -p 的存在性探测不再做策略门控，写检查只覆盖实际创建的层级（先检后建、拒绝时零副作用）；只授权单个文件即可写入，与 edit/mkdir/remove「谁被创建/修改就查谁」同口径。
- browser/cua 改为 hosts_tools/1 typed 方法声明，RTC 和 NATS 共用鉴权与调用分发器；宿主不再托管其业务 session/operation/resource。
- browser 迁入 Go，自管独立 Chrome 与 pipe CDP；删除 Electron browser 引擎、TCP provider 和旧调用入口。Desktop 只注入 Chrome 默认路径。
- cua 驱动、窗口、快照状态迁入独立工具。前端 browser viewer 改为只读帧流和显式输入接管。
- 当前协议、配置、测试和范围见 [hosts-tools.md](docs/reference/hosts-tools.md)。文件管理与普通 exec 本次不迁移。
- 移除会话授权撤销与断线清空：删除 `authorization.revoke` 动作、origin 拉黑窗口与 NATS 断线自清；临时授权改为纯进程内存态（按 Session 隔离，仅随进程退出/重启清空），无调用方的 `fsauth/netauth.ResetTemporary` 一并删除。

- **host 执行等待语义回归（破坏性）**：执行等待 = 请求 `timeout_ms`——到点未完成即返回执行记录（background=true + id），进程继续运行，运行预算回归执行管理器自有超时；删除 `execution.wait_ms` 与 `execution.output`（含显式日志留存），执行日志统一由 exec 分配、随记录过期清理；控制方法（commands/bg_*/grant）直呼不建执行记录；幂等摘要只绑定调用内容与授权等级（等待时长可改）。

## v0.7.0 — 2026-09-20

### 破坏性变更

- **RTC 与服务器代理传输改走共享命令运行时（旧通道与 caps 上报不兼容）**
  （`protocol/hosts`（新）+ `libs/rtc` 重构 + `libs/host`）：RTC 拆分为
  hosts-control / hosts-data / hosts-live 三条数据通道，移除 `fschan` 私有
  文件通道；caps 按 rtc/proxy 分别上报协议与命令元数据，不再上报 mgmt code；
  新增代理请求主题 `u.{uid}.h.host_{id}.proxy.req`。依赖旧 caps 形态或 RTC
  文件通道的消费方需同步升级。

- **桌面端窗口呈现架构替换：WebContentsView 池 → 固定视口离屏窗口**
  （`desktop/electron-adapter.mjs`、`desktop/main.js`）：浏览器标签改为隐藏
  离屏窗口（DPR=1、后台不节流）渲染，JPEG 帧经 hosts/1 live 流推给平台页
  （ack 背压）；移除窗口层叠重排与 leader 键抓取（leader 会话交接行为不再
  存在）；页面输入统一为 `native:mouse/wheel/key/text/edit/reset` IPC。

### 新增

- **hosts/1 与 fs/1 线协议**（`protocol/hosts`（新）+ `protocol/fs`（新））：
  统一信封与错误模型（code/message/details/retry/effect）、准入 ticket
  （direct/proxy 分离签名、生命周期与时钟偏差约束、重放防护）、二进制流分帧
  与固定测试向量；fs/1 文件方法与结果 schema 由 RTC 与代理两种传输共用。

- **host 共享命令运行时与 fs/1 provider**（`libs/hostcmd`（新）+ `libs/hostfs`（新））：
  provider 目录与会话（resume token）、操作去重/查询/取消、有界执行与每会话
  配额；RTC/代理共用字节传输状态机（bytes.create/seal/read、seq/offset ack、
  重复块检测）；hostfs 提供 roots/home/stat/list/read/write/mkdir/remove/find/
  copy/move（条件写、原子替换、平台原生 move）。

- **桌面端浏览器窗口经 hosts/1 live 流呈现**（`desktop/browser/direct.mjs`、
  `input-queue.mjs`、`live-socket.mjs`（新））：browser 命令直连 dispatch；
  连续 move/wheel 输入合并推送；固定视口离屏页 JPEG 帧推送。

- **浏览器视口设置**（`cfg` + `api` + `ui/page/settings.html`）：`browser_width`
  / `browser_height`（默认 1280×720，范围 320–4096，越界回落），本地设置页
  可录入；旧客户端缺省字段保持原值。

- **新配置项**（`cfg`）：`hosts_upload_bytes` / `hosts_proxy_upload_bytes` /
  `hosts_streams`（零值使用设备默认 512 MiB / 64 MiB / 4）。

### 变更

- RTC/代理/命令服务装配到共享运行时（`libs/host` 适配器 + `libs/proto` +
  `api`）：provider 注册 Direct 通道；会话结束释放 UI/驱动绑定。
- RTC 实现重写（`libs/rtc/rtc.go`、`peer.go`、`live.go`；删除 `fschan.go`）。
- 桌面端（`electron-adapter.mjs`、`main.js`、`remote-preload.js`）：离屏窗口
  生命周期与视口归一（contain-fit 含入、显示坐标映射）；`native:frame` 转发；
  移除 `leader-grab.js`（含单测）。
- 文档：新增 `docs/hosts-direct-protocol-proposal.md`（直接通道设计记录）；
  `desktop/README.md` 更新离屏固定视口架构；`docs/design.md` 同步。

### 修复

- **proxy 票据按签发时间校验生命周期，容忍时钟偏差**（`protocol/hosts/proxy.go`）：
  签发窗口由签发者给定（issued_at + TTL 60s），接收方验证容忍 ±5s 未来签发
  且不延长过期；零/负/超长生命周期与超容差未来签发一律拒绝；配套用例覆盖
  偏差边界、合法 MAC 下窗口篡改，以及重发与断连后重放（`libs/hostcmd/access_test.go`）。

### 测试

- 协议向量与运行时单测扩充：hosts/1（ticket/stream 固定向量）、fs/1、
  hostcmd（runtime/access/transfer/live）、hostfs（fs/operations/copy）、rtc
  跨通道、browser（direct/input-queue/live-socket/viewport 等）。
- desktop `npm test` 113 例；live 回归新增固定视口/后台渲染/隐藏渲染用例
  （真 Chromium CDP）。

## v0.6.7 — 2026-09-18

### 破坏性变更

- **Chrome 扩展产品整体移除**：删除 `browser/`（MV3 扩展源码、options/popup、
  扩展端 PageFS/fsops、SDK 与 tools）及全部构建、分发与同步入口——Makefile
  `build-browser`、CI browser job（Release 不再产出 `aic-browser.zip`）、
  `desktop/scripts/sync-browser.mjs` 与旧 `vendor/browser` 打包路径；browser
  能力今后仅由桌面端提供，desktop 不再从扩展同步共享代码。

- **browser / cua 命令全面替换为 ui/1（不兼容旧用法）**：命令、返回、等级与
  错误语义整体重写，命令与等级的唯一来源 = `protocol/ui/schema.json`（Go/JS
  双端同读）。旧子命令与返回格式、裸 `@eN`、cua driver 参数透传与旧 `cua run`
  runner（`libs/host/cua_run.go` + `cua_runner.mjs`）均不兼容；旧 cua 输入法/
  键码机制（`cua_ime*`）一并删除。打包校验显式拒绝旧扩展代码路径。

### 新增

- **ui/1 统一交互协议（browser 与 cua 共用）**（`protocol/ui`（新）+
  `desktop/ui/protocol.mjs`（新）+ `libs/host/{ui_script,ui_response,cua_ui}.go`
  （新）+ `libs/vcore`）：统一目标模型（`target list/use/current`，绑定按会话
  隔离）、带快照身份的 ref（`@s…:eN`，过期返回 `stale_ref` 不自动换节点）、
  语义 locator（role/name、label、css、`--at` 图片坐标）与动作集
  （`open/navigate/snapshot/screenshot/read/get/click/fill/type/press/scroll/move/
  drag/set/wait/dialog/upload/download/eval` 等）；统一 UiResult——content
  默认文本分块（`[ui/1]` / `[target]` / `[action]` / `[observation]` /
  `[data]` / `[artifacts]` / `[warnings]` / `[error]`），`--format json` 同构；
  默认正文预算 12 KiB，完整结果落会话 `.ui/`，图片经 image_data/落盘通道。
  动作与观察分离：观察失败保留动作结果（`observation_failed`），效果无法确认
  返回 `effect_unverified`，断连时 `performed=unknown` 且不自动重试。

- **browser 端独立实现**（`desktop/browser/`（新）+ `desktop/browser-tool.mjs` +
  `desktop/electron-adapter.mjs`）：直接驱动 Electron CDP；network/console
  有界采集；`dialog accept/dismiss`（同步弹窗立即返回 `dialog_open` 与
  `action.performed=unknown`，控制命令返回 `browser_busy`，处理后续行结果在
  `data.resumed`，不自动接受/取消、不重放输入）；upload/download 经 host 文件
  授权；`eval` 运行于页面上下文（Danger）。

- **cua 端**：driver 会话过期自动恢复（当次 `session_expired` 不重放动作，下一
  条命令经同一 MCP 子进程 `start_session` 恢复，旧 target/ref 全部失效）；
  `apps/open/menu/window bounds/activate/clipboard/cursor/doctor`；原生 AX 与
  图片坐标两条定位路径，输入效果无法确认时返回 `effect_unverified`。

- **批量脚本 `run --code/--file`**（`libs/uiscript`（新）+ `cli` worker 入口）：
  browser/cua 注入同一 `ui` API（无 Node/require/fetch/setTimeout，延时用
  `ui.wait`）；由 host 以一次性纯 Go JS 解释器（goja）子进程执行，经 OS 只读/
  禁网沙箱启动（`nosandbox` 不豁免）；脚本与文件 ≤512 KiB、整个 run 要求
  Danger(3)、每步复用单命令调度与权限；限额：并发 4 worker、单脚本 256 步、
  日志 64 KiB、return 1 MiB、累计步骤结果 8 MiB；错误带 `code/step/result`，
  步骤结果记录在 `data.steps`。

- **持久执行日志**：host 按 session_id/msg_id 记录已授权 UI 请求——并发重发
  不重复执行，完成结果重放缓存，崩溃遗留 pending 返回 `outcome_unknown`，同
  ID 不同参数返回 `request_conflict`。

### 变更

- `libs/vcore` browser/cua 命令元数据与分级重写为 ui/1（Read 观察、Write 交互、
  Danger 用于 run/eval/activate/foreground）；`api` provider 注册增加 EndSession
  通道（会话结束释放 UI 绑定与驱动会话）；cli 增加隐藏 worker 子命令入口。
- 构建与 CI：Makefile 移除 browser 目标，release 仅含 cli+desktop；CI 在打包前
  运行 `go test ./protocol/ui` 与 `npm test --prefix desktop`；`check-asar` 改为
  递归校验入口模块的相对 require/import，并校验 `ui/schema.json` 内容。
- 打包：`electron-builder.yml` files 白名单更新（`browser/**`、`ui/**`；
  `protocol/ui/schema.json` 复制为 asar 内 `ui/schema.json`）；`desktop/package.json`
  移除 sync-browser 钩子，新增 `test` / `test:browser:live` 脚本。
- 文档：新增 `docs/ui-protocol.md`（运行时支持清单与验证入口）与
  `docs/ui-protocol-proposal.md`（设计记录）；README / desktop/README /
  design.md / host_sandbox.md 同步更新；删除 `docs/browser-client.md`。

### 测试

- 跨语言固定验收向量（`protocol/ui/testdata/cases.json`）由 Go 与 JS 解析器
  同跑；`npm test`（98 例）覆盖协议解析、结果渲染与 run 边界；live 验收覆盖
  真 Chromium CDP（输入、状态、ref 失效、截图、文件、网络/控制台、同步/嵌套/
  异步弹窗、query 与滚动）与 macOS 原生夹具（含会话恢复与旧 target 拒绝）。

## v0.6.6 — 2026-09-16

### 变更

- **四域统一 deny 优先，执行端策略不接受审批提权（行为变更）**（`libs/policy`（新）+
  `cfg` + `libs/{fsauth,netauth,host,exec_procs,vcore}` + `api`；`docs/host_sandbox.md`
  重写为执行策略与原生沙箱现状说明）：新增 `libs/policy` 共享原语包（fs_allow 条目
  解析含 `ro:` 只读前缀、exec/net 条目校验、`CommandAllowed`），cfg/fsauth/netauth/
  host 单源引用；cfg 新增 exec 域三键（`exec_policy`/`exec_deny`/`exec_allow`，默认
  open）+ `ValidateAuth` 在 Load/Save/api.SetConfig 前显式校验（坏配置不替换生效
  快照）+ `LockUpdate` 串行化本地配置读改写；判定收敛为 deny 恒优先（删除「具体度
  优先 / allow 覆盖 deny」——netauth 端口具体度、fsauth allowHit 覆盖、沙箱
  DenyOverride 三处同期移除），fs_policy=deny 下未命中 allow 的路径读写双拒（不再
  回落 3 级审批）；fsauth 新增只读授权（fs_allow `ro:` 前缀）与 RuntimeReadRoots/
  SystemCAReadPatterns 并入读范围、fs_deny 裸路径展开子树；host 新增 exec 域 grant
  （`grant exec <cmd> [--temp|--permanent]`）与会话授权生命周期（`_session_end`/
  NATS 断线/退出清临时授权）；执行端不再发起审批（waiting/NeedApproval 一律收敛
  rejected）；沙箱 fail-closed（沙箱路径）：planConfined 前置 validateProcessPolicy；
  nosandbox 免沙箱执行不再叠加本地 fs/net 策略校验——请求级经 Critical(4) 审批
  （granted 9 随签名下发）即执行，ssh/scp 内部管控调用与全局 no_sandbox 配置同属
  免沙箱来源；darwin
  seatbelt 默认 deny file-read* 后按 allow 显式放行、linux bwrap 改空根+只读白名单
  bind（工作区不再自动成为可写根）；vcore git 子命令分级补 branch（-d/-D/-m/-M/
  -c/-C/-f 破坏性标志为危险）。

- **浏览器扩展执行策略与 session grant**（`browser/src/sdk/execution_policy.js`（新）+
  `client.js` + `page_fs.js` + `background.js`）：扩展端 `ExecutionPolicy` 校验
  fs/exec 的 policy/deny/allow 条目（`ro:` 前缀、命令名形态；pathMatch 支持
  `*`/`**`/`?` 通配与路径归一），PageFS 读写前经 `checkFs` 判定；`AICClient` 内置
  `grant` 命令（fs|exec；`--temp` 会话内 / `--permanent` 经 `opts.saveExecutionPolicy`
  落盘并更新当前策略），会话授权按 sid 存放、断线/close/`_session_end` 清空；fs/exec
  未授权请求直接 error 与提示（不再回 waiting/need_approval），`_respond` 兜底把
  waiting 归一为 rejected（删除审批字段）；background.js 接线 `settings.executionPolicy`
  与 `saveExecutionPolicy` 写回。

## v0.6.5 — 2026-09-15

### 变更

- **本地配置回归独立窗口：不再依赖平台页/主窗状态**（`desktop/main.js` +
  `desktop/remote-preload.js` + `desktop/settings-preload.js` +
  `desktop/electron-adapter.mjs`；平台侧配套在 aic 仓 `ui/layout/os.html` +
  `ui/page/local/`；设计唯一源 = aic/docs/os_native_windows.md）：此前「本地配置」在
  主窗口内以 hostView 贴位渲染——托盘入口在平台页在线时经 `native:open-host` 通知
  平台页开 `/local/desktop` OS 窗口（配置可见性挂在平台页窗口模型上），平台不可达时
  整窗导航到本地设置页；平台页卡死/异常时配置进不去。改为独立设置窗口
  （BrowserWindow，系统边框，独立 partition + settings-preload，单例、关闭即销毁）：
  托盘「本地配置」直开，平台不可达首配时自动弹出（主窗停留 loading 提示）；不依赖
  平台页/主窗状态，主服务出问题也能改基本配置。同时删除主窗内 hostView 全链路：
  `applyHostLayout / ensureSettingsView / detachSettingsView / destroySettingsView /
  settingsInputTarget / clampRect`、`native:host-layout` IPC、
  `native:open-host / native:host-closed` 通知、z 序不变量收敛为 [tabs…, platformView]；
  `remote-preload` 删本地设置页分支与 `hostLayout/onOpenHost/onHostClosed`
  （`allowed:hosts` 只下发平台 host 数组）；`settings:close` 变为关窗口。设置页
  「获取」（探测 + 主窗跳 /hosts、配置窗保留）与「关闭」按钮行为不变。

- **windows 盘符虚拟根 + 路径归一收口（行为变更）**（`libs/host/osvfs.go` 重设计 +
  `libs/proto/path.go` + `libs/vcore/{env,ls,rg}.go` + `libs/fsauth/fsauth.go` +
  `libs/host/dispatch.go`；设计 = aic/docs/instruction_sets_v2.md §2.1.1 盘符路径一节，
  实施记录 = docs/host_sandbox.md §13）：win host 的 `/` 从「当前盘根」改为虚拟挂载
  根（`ls /` = 盘符列表、不递归；`rg /` 拒绝；`/` 上文件操作与非盘符绝对路径报错）；
  规范形 `C:/…`（盘符字母大写，裸 `C:` = 盘符根）；输入容错归一（`C:\…`、
  `/C:/…`、`//C:` 多斜杠前缀 → `C:/…`）收口于 `proto.NormalizeDrivePath` 单一纯函数
  （`ResolvePath` 主入口 + `OSVFS.winToOS` 执行层兜底共用——绝对路径先 `path.Clean`
  折叠多斜杠再判盘符形，归一结果中 `//C:`、`/C:` 形态不存在）；`rm /`/`mv /`
  与盘符根全部命中根保护（补 `rm /` 删当前盘根漏洞；`//C:` 多斜杠曾绕过等值比较——
  规则层见 `/C:`、执行层见 `C:\`，归一共用后消除）；`fsauth.canonical` 裸盘符按盘根
  展开。测试：proto 向量（含多斜杠前缀）/ winToOS 纯函数向量 / vcore 虚拟根行为 /
  fsauth 裸盘符 / `rm /`、`//C:` 绕过回归向量；darwin 全绿 + windows/linux 交叉编译
  通过，真机行为待 win 验证。

- **worker 保活窗口 + 本地配置窗原地重载**（`desktop/main.js`；平台侧配套 = aic 仓
  `ui/worker-keep.html`，go:embed——**发布顺序：先平台后桌面**，否则保活页 404 静默
  失效）：平台页是 nc SharedWorker 的唯一客户端，平台页刷新（Cmd+R）会销毁 worker/WS
  使整条 nc 通道冷启动；新增隐藏常驻窗口 `keepWorkerAlive` 加载平台根路径
  `/worker-keep.html`（同 URL 共享同一 SharedWorker 实例并持端口），worker/WS 跨平台页
  刷新保持存活；渲染进程崩溃原地重载、网络级失败 10s 重试（重试前比对当前期望地址，
  防切换平台后旧定时器拉回旧地址）。bind/unbind 成功后 `reloadSettingsIfOpen` 原地重载
  本地配置窗（展示 pod 侧最新凭证/连接状态）。

- **默认平台地址迁移至 ivec-ai.com**（`cfg/config.go` 默认值 + `Dockerfile` + `README` +
  浏览器扩展设置页 + browser SDK 兜底；本地 API CORS 信任名单与 desktop 平台白名单
  保留旧域 `ivec.ai` 兼容）：WS 握手不跟 301（旧域 301 重定向会使 NATS wss 握手报
  `invalid websocket connection`），默认 host 必须直连 `ivec-ai.com`；纯默认值替换，
  不做旧配置迁移。

## v0.6.4 — 2026-09-14

### 修复

- **桌面端打包补全：leader-grab.js 白名单 / vendor/browser 同步 / asar 校验**（`desktop/electron-builder.yml` +
  `Makefile` + `desktop/scripts/check-asar.mjs`（新））：v0.6.3 桌面包两处遗漏——① files 白名单漏了新增的
  `leader-grab.js`（main.js 启动即 `require('./leader-grab')`，缺失则主进程崩溃）；② Makefile 的 `desktop-*`
  只跑 cua-sync、未跑 sync-browser（npm predist 钩子对 CI 直调 electron-builder 不生效），`vendor/browser`
  未进包（`browser-tool.mjs` 静态 import 其 core，桌面端 browser 能力注册失败）。修复：白名单补
  `leader-grab.js`；新增 `browser-sync` 目标并接入三平台打包；打包后 `check-asar.mjs` 校验各入口相对
  require/import 均存在于 asar + `resources/backend` 后端二进制存在，不通过即构建失败。本地全链路验证：
  asar 含 `leader-grab.js` 与 `vendor/**`、校验通过。
- **check-asar.mjs 兼容 Windows 反斜杠路径**（`desktop/scripts/check-asar.mjs`）：@electron/asar 的
  listFiles 以 `path.join` 构建条目（Windows `\` 分隔、posix `/`），归一化统一为 posix `/` 形式 +
  空集合防护（此前 Windows 打包后校验误报「入口未进包」，其余平台正常）。

### 变更

- **macOS 包 ad-hoc 深签**（`desktop/scripts/after-pack-adhoc-sign.js`（新）+ `desktop/electron-builder.yml`）：
  `identity: null` 跳过后由 afterPack 钩子对 .app 做 `codesign --force --deep --sign -`（绕开 electron-builder 26
  直接 ad-hoc 的相机/麦克风失效坑，electron-builder#9529）。效果（本地 quarantine 模拟实测）：下载打开提示从
  「已损坏，无法打开」（只能 xattr 清隔离）变为「未打开——Apple 无法验证」（点「完成」后在 系统设置 →
  隐私与安全性 → 仍要打开 放行）。彻底免放行仍需 Developer ID 签名 + 公证。

> 注：v0.6.3 的桌面安装包（mac/win/linux）因上述遗漏不可用（启动崩溃），请改用 v0.6.4。

## v0.6.3 — 2026-09-14

### 破坏性变更

- **OS 原生窗口内容 P0：B 区/A/B 分区整体删除**（`desktop/main.js` +
  `desktop/electron-adapter.mjs` + `desktop/remote-preload.js` +
  `desktop/settings-preload.js` + `desktop/README.md`，删 `divider.html` /
  `divider-preload.js`；设计唯一源 = aic/docs/os_native_windows.md）：主窗口
  回到平台页恒满窗；AI browser 标签与「本地配置」设置视图（WebContentsView
  原生内容池）改由平台页 OS 窗口占位元素经新增 `window.aicDesktop.nativeWin`
  桥驱动贴位（rect/可见性唯一驱动源 = 渲染器；`native:state/tab-create/
  tab-close/tab-activate/tab-navigate/layout/host-layout` IPC 全走
  isPlatformFrame 白名单），隐藏 = z 序回落平台页之下（遮挡隐藏，隐藏态 CDP
  截图语义不变）。标签页 window.open 拦截转新标签（不再弹裸 BrowserWindow）；
  标题/URL/loading 经 `native:changed` 全量推平台页标签条。托盘「本地配置」：
  平台在线 → `native:open-host` → 平台 OS 开 `/local/desktop` 窗口贴位；
  平台不可达 → 主视图整窗加载本地设置页（remote-preload 本地分支给
  checkPlatform/openPlatform）。平台页整帧跳转/渲染进程崩溃 → 原生内容复位
  隐藏态。remote-preload 重构为平台白名单/本地 127.0.0.1 双分支。
- **OS 原生窗口内容 v2 反转模型**（`desktop/main.js` + `desktop/electron-adapter.mjs` +
  `desktop/remote-preload.js` + `desktop/README.md`；平台侧配套在 aic 仓
  `ui/os/wincontent.js` + `ui/layout/os.html`；设计唯一源 = aic/docs/os_native_windows.md）：
  平台页恒最顶且背景透明，原生内容（AI 标签池 / 设置 hostView）恒在其下（z 序不变量
  [tabs…, settings, platform]，标签池重排后经 onRestack 抬回）；可见性 = 页面整页 mask
  开洞（body mask-image SVG evenodd，「洞」= 内容区占位 rect），隐藏 = 撤洞 + 输入禁用，
  壳侧不再翻转 z 序（视图恒挂树，隐藏态 CDP 截图语义不变）。新增主进程输入路由：平台页
  `before-mouse-event` 命中洞 → preventDefault + 坐标翻译后 sendInputEvent 转发目标视图
  （含 sticky 拖拽捕获、mouseDown 焦点转移 wc.focus()）；wheel 不在该事件覆盖内
  （Electron 44 源码级依据）→ 页面 wheel listener → IPC `native:wheel` → 主进程命中复核
  + 符号换算（DOM deltaY 与 sendInputEvent 相反，deltaMode=1 按 40px/行）后转发。
  隔离实例真机自测（真 CGEvent 点击/键盘 + 渲染器级滚轮 + 独立 harness 页）：透明洞
  合成、洞内点击/拖拽/滚轮路由、洞外放行、焦点转移（打字进原生内容）、隐藏门控全部
  通过；平台侧新增 `buildHolesPath` 纯函数单测（8/8）。
- **修正（同日）——遮罩/弹窗不再触发内容隐藏**（`desktop/main.js` + `desktop/remote-preload.js` +
  aic 仓 `ui/os/wincontent.js` + `ui/page/local/browser.html` + `ui/page/local/desktop.html`）：
  v2 初版沿用 v1「遮挡即隐藏」语义（Alt/launcher/任何弹窗/浮窗出现 → 内容整隐）被废弃——
  反转模型的目的正是遮罩直接叠画。改为：① 洞只看结构条件（内容存在/rect 有效/页面可见），
  遮罩下内容保持可见（半透明可透出）；② 背景 mask 收敛到桌面背景层 `body::before`（内容
  元素背景透明 + 画布透明兜底；整页 body mask 取消，否则遮罩会被挖出洞）；③ 输入资格改
  页面侧判定（`elementsFromPoint`：洞内且栈顶为内容元素）→ `nativeWin.mouse / native:wheel`
  → 主进程复核 + 翻译下发（`before-mouse-event` 主进程路由废弃——壳无法感知 DOM 遮挡）；
  ④ 新增 `tracker.setEnabled`（0 标签空态撤洞）。真实实例复测：Alt/弹窗/浮窗覆盖下内容不
  隐藏，被盖处点击归遮罩、露出处点击进原生内容。
- **修正：桌面/设置窗口「一片白」——背景层未被挖洞**（aic 仓 `ui/layout/os.html` +
  `ui/os/wincontent.js`）：v2 修正版将整页 mask 收敛到桌面背景层时，背景层仍写作
  `body::before`——但平台框架会把布局样式作用域重写（`body`→`[vref="/layout/os"]`），
  运行时注入的 `body::before` mask 规则打不中真实伪元素；且 vhtml 会把页面 body 背景
  落在路由容器 `div[vsrc]` 上，该层也无处被挖 → 两处浅色层盖住洞（表现为「一片白」）。
  修复：①桌面背景改为布局层真实元素 `.os-backdrop`（引擎直接按洞打 mask，保留
  `body::before` 兼容分支）；②新增「祖先层逐层挖洞」（`data-native-cut` + 逐层 mask，
  自动覆盖 `div[vsrc]` 等所有会绘制的中间层）。带真实会话隔离实例真机验证：设置表单/
  网页内容均透过洞正常显示；真实点击分别落入设置视图与网页标签（计数均验证）。

### 新增

- **RTC 直连应答（2026-09-10，§6.4）**：新增 `libs/rtc`——owner 页面与设备的
  WebRTC DataChannel 直连（pion/webrtc v4 集成，纯 Go 无 cgo）。host 为纯应答方：
  `proto.Caps` 新增 `Mgmt{code,rtc}`（cfg `rtc` 开关，默认 true；关则不上报、
  不应答）；信令入向复用通配 inbox（`u.{uid}.h.host_{id}.rtc.in`，dispatch
  按后缀路由进 rtc 服务），出向 `u.{uid}.h.{id}.{ver}.rtc`；单 UDP mux（随机
  端口，防火墙友好）+ mDNS QueryOnly（解析浏览器 `.local` 化名候选）+
  60s 建连看门狗；DataChannel("fs") 鉴权帧（code 与本地管理 API x-aic-code
  同源，5 次失败锁 1 分钟）+ fs 帧协议（全 JSON 文本帧，32KB 内联阈值，
  48KB chunk 流式，8MB 发送高水位 backpressure）；fs 执行体复用 vcore.RunFS
  （granted=9 本地控制台信任级，fsauth 三域 deny/allow 照常生效）。
  环路对测 10 例（误码拒绝/鉴权+内联/64KB 流式结果重组/80KB 流式写注回/
  通道关闭 PC 回收/readbin 内联与流式精确往返、区间透传、错误帧、并发
  双路交错重组）。并发口径：响应/chunk 帧带请求 id 按 id 分流，设备端每请求
  独立 goroutine 执行、发送 sendMu 串行——readbin 页面侧并发（≤4 路信号量），
  fs 调用保持串行（2026-09-10 手机实网验证：华为浏览器 ArkWeb 直连建连 +
  4 路并发字节精确）。
- **readbin 二进制字节出口（2026-09-10 同批）**：帧协议新增 `readbin` op
  （直连控制台私有，不属于 fs 指令集）——`vcore.ReadBin`（新，libs/vcore/
  readbin.go：字节区间读 + fsauth 同一判定实例 + 单次上限 256MB）+ base64
  文本帧回送（bin:true + attrs{mime,size,total}，超 32KB 走 chunk 流）；
  供前端预览组件 SW 流式桥边下边播大二进制（视频/PDF 等）。同批修复实网首测暴露的 P1：
  `vcore.Result` 补 json tag（缺 tag 时 Go 序列化出大写键 Content/Attrs，
  页面按小写解析静默丢空——Go 对测反序列化大小写不敏感、JS mock 用小写，
  双双漏检；rtc_test 加线上契约断言防回归）与 P2 加固（fs 通道关闭即回收
  PC，此前未 authed 连接永不回收；连接数上限 16 防信令面洪泛）。
- **桌面端主窗口 A/B 左右分区**（`desktop/main.js` + `electron-adapter.mjs`，新增
  `divider.html` / `divider-preload.js`）：A = 平台页常驻左侧；B 区（右）默认收起，
  AI browser 标签创建时自动展开（标签从全遮挡隐藏改为 B 区可见），最后一个标签关闭
  自动收起；「本地配置」从独立窗口改为内嵌 B 区设置视图（settingsView 保持 B 最前，
  新标签不顶掉正在编辑的设置页，关闭后露出标签或收起 B）。分隔条可拖拽调宽
  （B≥360 / A≥400，拖拽时覆层接管鼠标），宽度持久化 `userData/b-width.json`。
  adapter 新增 `tabControl.relayout`（resize/拖拽重设标签 bounds）与 `onTabsChanged`
  钩子，`hideAiTab` 修正 z 序（先重挂再置顶平台页，终态遮挡成立）。
  设置页卡片宽度响应式（`min(520px,100%)` + border-box）适配窄 B 区。
- **托盘「打开配置目录」**（`desktop/main.js`）：菜单新增项用系统文件管理器打开 Go
  后端配置根（`os.UserConfigDir()/aic`：config.yaml / aic.log / browser 状态同根）。
  Electron 侧按平台推导同一路径（darwin `~/Library/Application Support/aic`；
  win32 `%APPDATA%/aic`；linux `${XDG_CONFIG_HOME:-~/.config}/aic`），目录缺失时先建再开。
- **本地配置页三域授权编辑**（`ui/page/settings.html`）：fs / net / ssh 三域各一组
  policy 下拉（deny=仅允许名单放行 / open=除拒绝名单全放）+ deny / allow 名单编辑器
  （条目增删，回车或按钮添加）。保存随 set_config 全量提交九键（空数组 = 清空，匹配
  后端整体替换语义），条目形态校验由后端既有逻辑报错；卡片超高改为整页滚动（原 flex
  居中布局超高会截顶）。后端九键 API 此前已就绪，本次纯前端接入。
- **cua cursor 子命令**（`libs/host/cua.go` + `libs/vcore/{meta,levels}.go`）：`cua cursor on|off|state|motion|theme <id>` 控制 agent 光标浮层——驱动 MCP `set_agent_cursor_enabled` / `get_agent_cursor_state` / `set_agent_cursor_motion` / `set_agent_cursor_theme` 的 argv 面（motion 参数经未知 flag 透传）。背景：Windows 上浮层是覆盖整个虚拟屏的透明点击穿透分层窗口，cua 操作后残留导致全系统鼠标指针闪烁（cua-driver 0.25.0，同类症状 openai/codex#34340）；host 的 cua-driver MCP 子进程常驻复用、浮层不随操作销毁，`cua cursor off` 是无摩擦止血入口。
- **cua 声明基线 Write(2) → Read(1)**（`libs/vcore/meta.go` Decl）：声明层不设 Write 地板，读类子命令动态降级不再被 max(声明, 动态) 吃掉（对齐 git/json）；cursor 全子命令 = Read(1)。写/危险动作仍由 cuaRequired 动态提升。
- **原生窗口 leader 键抓取（会话焦点交接）：焦点在原生内容时 OS 布局快捷键保持可用**
  （`desktop/main.js` + `desktop/leader-grab.js`（新，含 `leader-grab.test.js`）+
  `desktop/electron-adapter.mjs` + `desktop/remote-preload.js`；平台侧配套在 aic 仓
  `ui/layout/os.html`；设计唯一源 = aic/docs/os_native_windows.md §6）：
  此前点击进原生内容（AI 标签 / 设置 hostView）后壳侧 `wc.focus()` 把键盘焦点整体交给
  内容，平台页收不到 keydown，leader（编排模式 / launcher / 窗口动作）全部失效（v1 起
  已知行为）。现壳对每个原生内容 view 挂 `before-input-event`：leader 集合（页面经
  `native:leader` 同步，默认空 = 不抓取、旧平台页自然降级）精确命中 → preventDefault
  （该键不进内容）+ 经 `native:keys` 转平台页合成 `KeyboardEvent`（复用既有 keymap/编排
  链路）+ 键盘焦点临时交接平台页；会话期间物理键全由平台页原生接收，leader 释放（壳在
  平台页侧 keyUp 判定）→ 焦点自动交还来源内容视图（launcher 等经 `native:focus` 保留
  焦点）。**不做逐键转发的原因**：Chromium 对被处理（handled）的 keyDown 会连带抑制其后
  所有 keyUp/char（`render_widget_host_impl.cc` 的 `suppress_events_until_keydown_`），
  壳侧观测不到 leader 释放、编排退出必然卡死（Electron issue #37336 官方确认 intended）
  —— 焦点交接后释放是平台页上的真实事件，该限制自然绕开。中止清理：应用失焦 / 平台页
  reload 或崩溃 / 平台焦点被用户移走。已知代价：与 leader 集合精确相等的组合（默认 Alt）
  在原生内容中不再可用（macOS Option+←/→ 词跳转 / Option 字符输入等）；leader 可在设置
  改键规避；多修饰键 leader 的前置分量先落内容（集合完成才起交接）。
- 验证：`node --check` 全绿；`leader-grab.test.js` 5 例全绿（normMods / modsOfInput 两端
  归一 / leaderHit 进入判定 / leaderReleased 释放判定 / 载荷）；`vhtml check`（aic 仓
  os.html）OK。
- 生效：桌面端重启后生效（main.js/preload 改动）；平台页随 aic 仓热更新。

### 变更

- **browser screenshot 对齐 §2.2 图片投递标准：超 600KB 端内阶梯压缩后附 image_data**
  （`browser/src/tools/browser/core.js`）：此前仅按 base64 长度硬阈值（1.4M 字符）判断，
  超限直接降级仅 path，与 aic 规范「≤600KB 端内压缩」不符。现与 vcore image.go /
  page_fs.js 同算法（质量 80/60/40 → 0.5 倍逐级缩尺寸，JPEG、白底）在页面环境经
  evalIn 压缩（desktop 主进程/扩展 SW 均无 canvas 的公共交集），结果附 `image_data` +
  `image_compressed` 备注（格式与 cua snapshot --png / fs.read 一致）；压缩失败才降级仅
  path 并在 content 显式提示（不静默丢图）。原图仍整幅落 `/screenshot/`。单测
  （core.test.js）/文档（browser-client.md、background.js help、README）同步。
- **RTC 直连新增 writebin 二进制字节入口（与 readbin 对称，2026-09-12）**：帧协议新增
  直连控制台私有 op `writebin`（不属于 fs 指令集）——载荷 = 文件字节 base64（≤frameInlineLimit
  随 head `text` 内联，超限 `stream:true` + chunk×N + end 重组解码），执行体 =
  `vcore.WriteBin`（新 `libs/vcore/writebin.go`：Resolve→CheckPath→CheckPolicy write 级
  （deny 恒拒）、MkdirAll 0o755、0o644 整文件覆写、256MB 上限），host client 以同信任级
  （granted=9）接线。用途：平台 `$fs.put` 的二进制内容（PNG/zip 等）经此落盘（页面侧此前
  文本化导致二进制损坏，平台侧配套修复）。验证：`rtc_test.go` 新增内联/流式/错误帧四例 +
  `writebin_test.go` 四例；`go test ./libs/vcore ./libs/rtc` 全绿。

### 修复

- **header 全屏按钮无效：创建窗口时显式传 `fullscreen: false` 毒化 NSWindow**（
  `desktop/main.js`）：macOS frameless BaseWindow 创建时传 `fullscreen: false`
  → 之后 `setFullScreen(true)` 恒 no-op（Electron 33.4.11 最小复现：显式 false
  2/2 失败、不传该键 2/2 正常）。改为只在启动即全屏时传 `fullscreen: true`。
  排查路径：渲染侧探针确认 IPC/白名单全通且 1.5s 延迟后 `isFullScreen()` 仍
  false → 同二进制隔离实验逐项二分（maximise/子 view/resize 监听/加载内容均
  无关）→ 唯一定位到创建选项。
- **remote-preload 本地分支误吞平台页**（`desktop/remote-preload.js` +
  `desktop/main.js`）：本地设置页判定原先按 hostname（`127.0.0.1|localhost`），
  平台开发态跑在 localhost:4000 时被误判为本地页——只暴露设置子集，窗口控制/
  nativeWin 全部缺失（症状：header 窗口按钮渲染但点击无效、AI 建标签不开窗、
  托盘本地配置无反应）。改为按主进程下发的精确 host:port（`allowed:hosts` 下发
  形态改 `{hosts, local}`）；`isLocalFrame` 同步收紧为 `127.0.0.1:<port>`。
- **视图菜单三个 role 在 BaseWindow 上崩溃**（`desktop/main.js`）：
  `role:reload/toggleDevTools/togglefullscreen` 找 `focusedWindow().webContents`，
  BaseWindow 无 webContents → undefined 异常（点「开发者工具」报错）。改为显式
  handler（platformView.reload / toggleDevTools / mainWin.setFullScreen）。

- **本地配置页：授权区样式丢失 + 操作会关闭页面**（`ui/page/settings.html` +
  `desktop/main.js` + `desktop/settings-preload.js`）：三域授权编辑器
  （renderAuth/listEl）是运行时 DOM，组件样式默认选择器只命中编译期节点
  （[vrefof]）→ 选择器统一加 `body ` 前缀走作用域穿透；「保存」不再跳转
  （只落盘/按需绑定/原地提示），「更新」改名「获取」且打开平台页不再关闭
  设置视图，删除「返回平台」（桌面 A/B 同窗后多余）。
- **Windows 桌面端 Alt+Space 弹系统菜单**（`desktop/main.js`）：Alt+Space 走系统
  DefWindowProc 弹窗口菜单（还原/最小化/最大化/关闭），且 WM_SYSKEYDOWN 被系统消费——
  页面收不到 keydown，应用内 launcher 快捷键（keymap 默认 leader=Alt + space）失效。
  现窗口聚焦期间 RegisterHotKey 抢占该组合（系统不再弹菜单），命中后把 Space 键回注
  平台页，走页面既有 keymap（改键位跟随）；失焦即注销；桌宠窗聚焦时仅吞掉。
- **设置页「关闭」按钮恒隐藏：setup 阶段碰 $refs**（`ui/page/settings.html`）：
  按钮显示逻辑原先写在 `<script setup>` 里 `$refs.btnClose.style.display = ''`——
  vhtml 契约 setup 在 DOM 编译前执行、`$refs` 尚不可用，该行失效 → 按钮恒
  display:none（hostView 内「关闭」从未可见；关闭链路 closeSettings → 销毁视图
  + host-closed → 关 OS 窗口因此从未生效）。改为声明式：setup 只放 `canClose`
  布尔标记（桥存在性判断），模板 `v-if` 渲染。
- **策略错误保型上抛：cloud 内联执行链的审批/拒绝不再被拍平**（`libs/proto/errors.go` +
  `libs/vcore/{result,curl,fileops,json,write}.go`）：执行链在把 VFS 错误归一为 exec/fs
  指令错误（`%s` 拍文案）之前，先经新增的 `proto.StrategyError` 提取 `*proto.ApprovalError` /
  `*proto.DeniedError` 并保型上抛——审批/拒绝语义靠类型判定（StateOf / 信封 / 审批流），
  拍平即降级为普通执行错误。背景：cloud 内联执行没有 host 信封通道（StateOf→NeedApproval
  转换只在 host 侧），GatedFS 写分级兜底依赖 proto 类型判定进入审批流——此前 curl -o /
  json / fs write 等遇 3 级写区报「fs: write requires fs level 3」却不弹审批。修复：
  `execVFSErr` / `fsVFSErr` 接入 curl -o、fs write/edit/cp/mv/rm、json（host 信封路径与
  cloud 内联路径两条语义现各自接全）。验证：`go test ./libs/proto ./libs/vcore` 全绿
  （保型（含 wrapped 链）/ 非策略归一 / curl -o 集成三组新用例）。
- **沙箱放行系统 CA 只读：修复沙箱内 curl error 77**（`libs/fsauth/sysca*.go`（新）+
  `libs/exec_procs/{exec_procs,sandbox,spawn}.go`；文档 `docs/host_sandbox.md` §12.7）：
  deny 通用表 `**/*.pem` 的意图是私钥/凭证，但同样命中系统公共 CA bundle——沙箱内 curl
  等因无法加载证书 https 全断（stat/读被拒，error 77；网络层本身正常，`-k` 可绕）。
  新增**只读**放行通道：`fsauth.SystemCAReadPatterns()`（darwin：`/etc/ssl/cert.pem`、
  `/etc/ssl/certs/**`、Homebrew `openssl@*`/`ca-certificates`（arm64/intel 双前缀）；
  linux：发行版 CA 目录；windows nil；与 deny 同口径 canonical+字面双形态）→
  `confineSpec.readAllow` → darwin seatbelt 在 deny/override 之后追加 `(allow file-read*)`，
  恒不输出 `file-write*`（写系统 CA = 自定义信任根注入）；linux bwrap 并入覆盖判定
  （当前 no-op，对齐防护）。验证：seatbelt 形态断言（allow 在 deny 后 / 写级无 write
  allow / 零值无输出）+ 平台清单用例 + 沙箱内 `curl https://…`（默认 CA）直 200。
- **壳 provider 注册竞态：启动窗口期注册丢失导致 caps 缺 browser**（`libs/host/runtime.go` +
  `libs/host/register.go`）：register 请求可能先于会话就绪到达（`rtClient` 尚未赋值），
  彼时只更新进程级 provider 注册表、未并入已构建的命令表，Connect 尾部发布的 caps
  因此缺少 browser（平台判 exec browser 未声明而拒绝）。修复：Start 在 `rtClient`
  赋值后对账一次（`syncProviders`），有变化补发 caps。实测依据：09-12 17:39 日志
  `provider/register`(200) → `connected to NATS` → `caps published (14 commands)`。
- **后端子进程孤儿看门狗**（`cli/main.go`）：desktop 形态（Electron 壳 spawn）下父进程
  被强杀/崩溃时不会走 will-quit 清理，子进程滞留为孤儿；新增父进程看门狗（轮询 ppid，
  消失即自行退出）。仅 desktop 形态启用，cli 常驻用法不受影响（Windows 无此语义不触发）。
- **main.js will-quit 回收注册提前**（`desktop/main.js`）：杀后端子进程的 will-quit
  原先注册在 start() 末尾，spawn 超时/启动中途失败等提前退出路径漏 kill 留下孤儿；
  改为启动流程最前注册（幂等）。
- **browser 扩展 page_fs.js 与平台侧恢复逐字节同步**（`browser/src/sdk/page_fs.js` +
  `browser/src/sdk/file_search.js`（新）+ `browser/options/files.js`）：两副本自 09-06
  起漂移——平台侧 search() 已重构为 file_search basename glob 契约（glob/limit/depth、
  仅匹配文件名、大小写敏感），扩展侧仍是旧 walk+子串签名；本次恢复 `cmp` 逐字节一致，
  扩展 options 搜索改用结构化签名 `search("/", {glob, limit})`（查询转 `*q*` glob，
  特殊字符映射 '?' 与 shortcut_fs 同款）。`node --test`（扩展）127 例全绿。

> 排查背景：09-10/11 桌面端 UI 测试期由 exec 沙箱内反复启动测试实例（每轮 spawn 一个
> 后端），测试替换时漏回收；且沙箱下读不了 config.yaml（无 key 不连平台）、写不了
> 日志（lumberjack 轮转 rename 被拒）——累计残留 5 个测试实例后端（完全隐形、占端口
> 空转），09-12 已逐一排查清除。

### 工具链：Electron 33.4.11 → 44.3.0（2026-09-10）

- **背景**：33 早已不在安全维护窗口（官方只回补最近 3 个大版本）且落后当前稳定线
  10 个大版本；升级到 44.3.0（Chromium 130 → 152 / Node 20 → 24），
  electron-builder 25.1.8 → 26.15.3。
- **API 迁移**：`session.setPreloads`（35 起废弃）→ `registerPreloadScript({type:'frame',
  id:'aic-remote-preload'})`；平台页 `setZoomMode('disabled')` 硬钉 zoom=1
  （nativeWin 坐标契约从“页面未启用 zoom”的约定改为框架保证）。
- **下载流变化（42+）**：`electron` 包不再 postinstall 下载二进制，改为首次运行/
  打包时按需下载（`npx install-electron --no` 可显式预下）；
  `ELECTRON_SKIP_BINARY_DOWNLOAD` 移除，镜像经 `ELECTRON_MIRROR` /
  `NPM_CONFIG_ELECTRON_MIRROR` 生效。
- **影响核对**：macOS ≥13（本机 26.6.2 ✓；CI macos-14/15 ✓）；32 位构建取消
  （只出 x64/arm64 ✓）；renderer `clipboard` 移除（平台用 web 面 ✓）；dialog
  `defaultPath` 默认 Downloads（只用 showErrorBox ✓）；Windows 全屏隐藏菜单
  （win 无应用菜单 ✓）；PDF OOPIF 与 ANGLE 静态链接列入回归面。
- **验证**：`node --check` 全绿；`go build ./...` 绿；`npx electron --version`
  = v44.3.0；GUI 冒烟通过（窗口控制/全屏、Alt+Space、托盘本地配置、AI browser
  建标签与隐藏标签截图）。

### 测试

- 托盘配置目录 / 设置页授权区 / A/B 分区：`node --check desktop/{main,settings-preload,divider-preload}.js`
  绿；`vhtml check ui/page/settings.html` 绿；`go build ./...` 绿（ui embed 重编译通过）。
- Alt+Space 回注机制（隐藏窗口 + `webContents.sendInputEvent`）：页面收到 `{code:'Space', altKey:true}` 的 keydown/keyup（keymap 匹配条件），`globalShortcut.register('Alt+Space')` 合法返回 true。
- `TestMapCuaArgv`/`TestMapCuaArgvErrors`（cursor 成功/报错）、`TestCuaRequired`（cursor 全 Read）、`TestCuaDecl`（基线 Read）；`go build ./...` + `go vet ./libs/{host,vcore}` 绿；`go test ./libs/vcore ./libs/host` 除既有环境性失败（TestVcoreVectorsOnOSVFS 的 .env 用例在平台沙箱内 EPERM）外绿。

## v0.6.2 — 2026-09-09

### 修复

- **本地配置页保存被连接失败阻断**（`ui/page/settings.html`）：保存改为先落盘
  （set_config）→ 凭证改动过才 bind → 探测跳转；bind 失败不再中断保存（只提示
  “地址已保存；凭证未生效”），探测失败改中性提示，本地服务断开时提示重新打开
  配置页。修复换平台/改地址时“链接失败导致保存不了”。
- **桌面端换地址后新平台页无本地通道**（`desktop/main.js`）：注入白名单随
  `platform:open` 增量更新——改地址后新平台页恢复 `window.aicDesktop` 注入
  （绑定面板/窗口控制不再失效）。

## v0.6.1 — 2026-09-09

### 修复

- **Windows desktop 启动 ENOENT**：`Makefile` 的 `backend-bin` 用显式 `-o .../aic-backend`
  构建，而 go build 显式命名不会自动补 `.exe`（仅默认命名会）——Windows 包里是
  `resources/backend/aic-backend`，`main.js` 却固定 spawn `aic-backend.exe`，启动即
  `spawn ... ENOENT`（自 v0.5.4 Electron 迁移起存在）。现按宿主平台补扩展名，并新增
  Windows 打包后断言；顺带清理跨平台残留二进制（旧 Windows exe 曾被塞进 mac 包）。

## v0.6.0 — 2026-09-09

### 破坏性变更

- **移除 agent-browser 依赖**（`refactor(host)!`）：Go 侧删除外部 CLI 桥接与探测。
  browser 能力改由**壳 provider 机制**提供——desktop 经 Electron CDP 原生实现，
  插件与 desktop 共享同一份平台无关 core。

### 新增

- **三域授权模型**（fs / net / ssh × policy / deny / allow，`libs/fsauth` + `libs/netauth`）：
  每域默认立场 + 拒绝/允许列表（拒绝恒优先，显式允许可覆盖拒绝）、内置根、会话级临时
  grant 与 `--permanent` 落盘；`set_config` / `grant` 动态生效，无需重启。
- **exec 进程沙箱**（`libs/exec_procs`）：darwin `sandbox-exec`（Seatbelt）/ linux
  bubblewrap / windows 受限令牌 + 能力 SID ACL；按授予等级选 profile（read-only /
  workspace-write）、敏感环境变量清洗、资源限制、网络域出站闸；无可用后端 **fail-closed**。
  请求级 `nosandbox` 恒提升 Critical(4) 单独人工审批，审批通过（9）本身不豁免沙箱。
- **cua 一级命令**（desktop 本机 GUI 自动化，Go 原生桥接 cua-driver MCP）：
  感知 `apps`/`windows`/`snapshot`（AX 树 + `--png` 截图 + `--grep` 过滤）、动作
  `click`/`type`/`key`/`hotkey`/`scroll`/`drag`/`menu`/`set-value` 等、typed browser 家族
  （`bprepare`/`browser-state`/`navigate`/`bclick`/`btype`/`bend`）、`run` 脚本批处理
  （本地桥 + node runner）、输入法护栏（键盘动作自动切英文布局、非 ASCII 走剪贴板粘贴）、
  会话空闲结束后自动 `start_session` 重建并重试；`--delivery foreground` 与
  `--scope desktop` 提级 Danger(3) 逐次审批。
- **ssh / scp 一级工具**：独立目标闸（ssh 域 Policy），本机侧走 fsauth 门控。
- **desktop 内置 cua-driver 发行物**：`desktop/cua.json` 固定版本 + sha256，
  `scripts/sync-cua.mjs` 同步到 `vendor/cua → resources/cua`（macOS `CuaDriver.app`、
  win/linux 裸二进制 + UIA worker/cursor theme），`main.js` 注入 `CUA_DRIVER_PATH` /
  `CUA_DRIVER_APP`，用户零安装（macOS 首次仍需系统弹窗授予辅助功能/屏幕录制）。

### 变更

- browser 指令集 **core/adapter 拆分**：平台无关核心 `browser/src/tools/browser/core.js`
  + 插件 `chrome-adapter` / desktop `electron-adapter`（Electron CDP 原生接入）。
- desktop 主窗口改为隐藏「AI 工作区」标签页模型（browser 全程后台）；换新图标。
- 本地管理页 / 托盘细节调整（配置视图不暴露隐藏项）。

### 修复

- browser `get count` 返回匹配数量；`read` 截断改二分收刀（100K 上限）。
- desktop 壳通道 ESM 装配（`vendor/` 下 `type: module` 声明，避免 CJS 误解析）。

### 构建 / 发版

- 打包前自动 `cua-sync`（Makefile 目标 + npm `predist*` 钩子，sha256 校验，支持
  `--asset` 离线通道）。
- CI（`.github/workflows/build.yml`）：tag `v*` → desktop 全平台 + cli 全平台 +
  browser zip → `gh release create`（自动生成 release notes）。
