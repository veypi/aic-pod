# ivec ai · iOS 壳与内嵌执行端

iOS 客户端（SwiftUI 原生壳 + 平台 WebView 工作区 + 隐藏 WebView 内嵌 JS Host）。原生壳负责登录/协议勾选、Keychain 凭据与统一刷新、设置与账户注销入口、`window.aicHost` 桥、BLE Nearby 配置，以及内嵌 JS Host 的生命周期与原生方法。

跨端契约不在本文件重复，统一看：

- 壳流程与验收：[../../docs/reference/mobile.md](../../docs/reference/mobile.md)
- `window.aicHost` 工作区桥：[../../docs/reference/client-bridge.md](../../docs/reference/client-bridge.md)
- 内嵌 JS Host 与隐藏桥契约：[../../docs/reference/mobile-host.md](../../docs/reference/mobile-host.md)
- BLE Nearby 配网：[../../docs/reference/nearby.md](../../docs/reference/nearby.md)
- 上架与签名清单：[../../docs/guides/release.md](../../docs/guides/release.md)

| 项 | 值 |
| --- | --- |
| 应用名 / 内部品牌展示 | `ivec ai`（`AppConfig.appName`，商店/备案/软著锚点） / `ivec.ai`（`AppConfig.displayName`） |
| Bundle ID | `com.ivec.ai` |
| 最低系统 | iOS 17.0（Watch 附属端 watchOS 10+） |
| 团队 | `CC6VQMAF97`（Beijing Qiongju Technology Co., Ltd.） |
| 默认服务器与工作区路径 | `https://ivec-ai.com`（`AppConfig.defaultServer`）+ `"/"`（`AppConfig.workspacePath`） |
| 许可证 | MIT（随 aic-pod 主仓） |

## 目录结构

```text
mobile/ios/
├── IvecAI.xcodeproj/              # 由 scripts/gen-project.py 生成（新增源码后重跑生成器）
├── IvecAI/
│   ├── App/                       # AppConfig、AppCoordinator（桥方法接线与生命周期）
│   ├── Features/
│   │   ├── Auth/                  # 原生登录/注册、Apple 登录等
│   │   ├── Nearby/                # BLE framing、CoreBluetooth 通道与配置服务
│   │   ├── Workspace/             # 工作区 WKWebView 容器与标签会话恢复
│   │   ├── Settings/              # 原生设置
│   │   └── Watch/                 # iPhone 侧 Watch 快照与 Realtime broker
│   ├── Resources/                 # Info.plist、PrivacyInfo.xcprivacy、Assets、mobile-host.html、l10n.json
│   └── Shared/                    # AuthManager、Keychain、ServerOrigin、偏好、AicHostBridge、移动 Host 桥
├── IvecWatch/                     # watchOS 单 target App
├── Shared/WatchContract.swift     # 双端通信 DTO（不含 refresh token）
└── scripts/                       # 工程生成、构建与回归测试脚本（test-*.sh）
```

注：隐藏 JS Host 产出的 `IvecAI/Resources/mobile-host.html` 由 `mobile/host-runtime` 的 `npm run build` 生成并同步。

## 构建与运行

前置：Xcode（含 iOS 17+ SDK）与 Python 3。本机 `xcode-select` 若指向 CommandLineTools，脚本通过 `DEVELOPER_DIR` 指定 Xcode（可用环境变量覆盖，不改全局设置）。Swift 宏插件在 exec 沙箱里可能受限，完整 `xcodebuild` 构建请在非沙箱终端执行。

```bash
cd mobile/ios
python3 scripts/gen-project.py      # 生成/刷新 .xcodeproj
bash scripts/build.sh               # iOS 模拟器 Debug 构建（含 Watch 依赖）
bash scripts/build.sh watch         # watchOS 模拟器 Debug 构建
bash scripts/build.sh run           # 安装到模拟器并启动
bash scripts/build.sh device        # 真机 Release 归档（需有效签名）
```

改了共享 JS Host（`mobile/host-runtime/src/`）后必须先打包并更新 Bundle 资源再重打 App：

```bash
cd mobile/host-runtime
npm test && npm run build
```

## 与服务端的接口约定（壳侧）

| 用途 | 接口 | 说明 |
| --- | --- | --- |
| 公共配置与法务清单 | `GET /vb/api/config` | 读取公开配置（如协议 URL / `auth.legal_documents` 等，以 `AppConfig` 与解析模型为准） |
| 密码登录 / 注册 | `POST /vb/api/auth/password/login/begin\|finish`、`/password/register/begin\|finish` | 本地 Bundle OPAQUE WASM 计算，不发明文密码；认证 Cookie 由原生保管并镜像到 WKWebView |
| 刷新 | `POST /vb/api/auth/refresh` | 带同源 `Origin` 与 refresh cookie，原生 `AuthManager` singleflight，成功后重同步 WebView Cookie |
| 注销账号 | `DELETE /vb/api/auth/account` | 调平台账号注销接口（启用邮件/短信验证时需带 `code_type/code`），成功后清本机凭据 |
| 登出 | `POST /vb/api/auth/logout` | 吊销服务端会话；本地设置页退出走吊销，加载失败面板的退出只清本机状态 |

壳是登录态唯一所有者：档案按完整 `ServerOrigin`（scheme + host + port，含路径部署规范化）隔离存 Keychain；冷启动、切服与回前台临期先 refresh，网络错误保留档案并显示原生重试覆盖层，不把过期 Cookie 强交给网页。

## 工作区桥 `window.aicHost`（iOS 端实现）

协议以 [`docs/reference/client-bridge.md`](../../docs/reference/client-bridge.md) 为准。iOS `AicHostBridge.swift` 注入：

- `capabilities`：`auth: true`、`accountDelete: true`、`settings: true`、`screenshot: true`、`nearby: true`、`pageStorage: true`、`theme: true`、`locale: true`；`share/clipboard/files/notify/external/deeplink` 当前均为 `false`。
- `aicHost.call` 已处理：`app_info`、`auth_state`、`auth_refresh`、`auth_sign_out`、`auth_open_login`、`account_delete`、`settings_open`、`screenshot`（`WKWebView.takeSnapshot` PNG data URL）、`theme_get/set`、`locale_get/set`、`page_error`、`tab_session_save`、`nearby_scan`、`nearby_configure`、`nearby_detach`。
- 便捷子对象：
  - `aicHost.nearby.scan(timeout)` / `configure(params)` / `detach(hostID)`（对应上述 `nearby_*` 调用）；
  - `aicHost.fs.*`（对应原生 `fs_stat` / `fs_list` 等 10 个 PageFS 原语，落盘在 App 沙盒 `Library/Application Support/page_storage/`，不按账号/服务器分目录）。
- 事件：`auth.changed`、`navigate` 以及偏好同步的 `theme.changed`/`locale.changed`；关键状态变化后前端仍会重读校准。

**不要混淆**：日历增删改查（`calendar_*`）与电池/设备信息等原生方法属于**隐藏 WebView 的 JS Host 原生桥**（`window.aicMobileHost` ↔ `invoke.method`，见 `mobile-host.md`），不是工作区 `window.aicHost.call` 的方法。

隐藏 JS Host 的 `status` / `statusJSON()` 对象带有 `upgrade_required` 字段：当服务端最低协议版本（公开 `GET /api/link/protocol` 返回的完整标签 `min_protocol_version`）高于本机 `CONNECT_PROTOCOL_VERSION`（如 min `"aic/1.1"` > 本机 `"aic/1"`）且确认过旧时，JS Host 发 `state:"error"`、`upgrade_required:true` 状态并停止自动重连（重新 `start()` 重置）。iOS 壳当前在 `MobileHostRuntime.swift` 中仅保存 `lastStatus` 与打日志，尚未弹专门的 `upgrade_required` 原生升级提示（待办见 `docs/development/todo.md`）。协议与常量唯一说明见 [`docs/reference/hosts-tools.md`](../../docs/reference/hosts-tools.md) 与 [`docs/reference/mobile-host.md`](../../docs/reference/mobile-host.md)。

## Watch 附属端（`IvecWatch/`）

Watch 不是独立账号客户端、也不是平台 Host：iPhone 持有登录态、Agent 列表与会话标识，Watch 经 WatchConnectivity 获取当前 access token 与已准备好的会话后直连平台 Realtime WebSocket（音频不经 iPhone 中转，refresh token 永不下发，access token 只在 Watch 内存，过期向 iPhone 续期）。Realtime 会话创建走当前平台 `/api/ai/realtime` 契约（只传当前模型等字段，不携带已退役旧字段）。

约束：

- 切账号或切服务器立即终止 Watch 对话并清理缓存；退表盘停止采集并断开。
- 注意平台实时会话单实例占用规则：网页端与 Watch 同时打开同一实时会话会互相抢占，避免并发测试同一 session。
- 无 WatchKit Extension、无 App Groups、无独立登录/服务器设置。双端 DTO 契约测试用 `scripts/test-watch.sh`。

## 安全与回归测试脚本

`ServerOrigin` 统一约束档案键、站内导航与桥来源校验：桥只注入并响应受信任服务器 origin 的**主框架**消息（同时核验 `message.frameInfo.isMainFrame` 与 `securityOrigin`），iframe 与站外页面直接发消息会被拒。

在 `mobile/ios` 目录运行（脚本内含纯逻辑测试；需要 Xcode 工具的用例在非沙箱终端跑）：

```bash
bash scripts/test-security.sh             # origin、档案隔离、Keychain/偏好相关回归
bash scripts/test-preferences.sh          # 偏好快照与双向同步
bash scripts/test-tab-session.sh          # 标签会话存档/恢复校验
bash scripts/test-watch.sh                # Watch 通信契约与隔离
bash scripts/test-nearby.sh               # BLE 分片与 Nearby 配置逻辑
bash scripts/test-mobile-host.sh          # 内嵌 JS Host 运行时/原生桥脚本契约
bash scripts/test-mobile-host-ensure.sh   # 移动端 Ensure/Issue 凭证与归属契约
bash scripts/test-apple-signin.sh         # Apple 登录控制器生命周期与取消错误分类
```

## 隐私与权限声明（`Info.plist` 实际值）

- `NSMicrophoneUsageDescription`：语音输入 / 朗读时使用麦克风。
- `NSBluetoothAlwaysUsageDescription`：发现附近设备并通过同一 BLE 通道完成网络配置与设备密钥写入（`Features/Nearby`）。
- `NSCalendarsUsageDescription` 与 `NSCalendarsFullAccessUsageDescription`：内嵌 JS Host 的 `phone.calendars` / 日程查询与增删改查能力在用户授权后使用日历。
- `PrivacyInfo.xcprivacy`：声明 required reason API（`CA92.1`）；不采集 IDFA，未声明通讯录或定位权限（如后续新增功能需同步更新 plist、`PrivacyInfo` 与 App Store 隐私问卷）。
- 原生设置页「系统权限」分组展示并申请这三项权限：麦克风/日历未决定（`undetermined`）时进入页面自动按序请求一次系统授权，蓝牙用只读 `CBManager.authorization` 查询、未决定时由临时 `CBCentralManager` 触发系统弹窗（不启动扫描、请求完即释放）；被拒后按钮变「去设置」跳 App 系统设置页，App 回前台自动刷新状态。
- 文案单一源 `client-bridge/l10n.json`（构建打进 App 资源）；只用标准 HTTPS 加密，`ITSAppUsesNonExemptEncryption = false`。
- 工程文件由脚本生成，不手工改 `project.pbxproj`；私钥/证书/Profile 一律放 gitignore 的 `signing/`，不入库。
