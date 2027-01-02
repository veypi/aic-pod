# 移动端壳与产品契约

本文规定 iOS、HarmonyOS、Android 原生壳的产品流程、认证与生命周期边界。三份协议各有唯一事实源，本文不复述细节：

- 工作区 `window.aicHost` 桥：[client-bridge.md](client-bridge.md)
- 内嵌 JS Host 执行端（`window.aicMobileHost`、QuickJS、`phone.*` 与受管 fs）：[mobile-host.md](mobile-host.md)
- 蓝牙近场发现与 direct 配置（外层配置协议 `aic_nearby/1`）：[nearby.md](nearby.md)

## 一、冻结标识与端型定位

| 项 | 值 |
| --- | --- |
| 应用名（商店 / APP 备案 / 软著锚点） | `ivec ai`（全小写 `ai`） |
| 品牌、域名与 App 内展示标记 | `ivec.ai` |
| 包名 / Bundle ID / bundleName | `com.ivec.ai` |
| 代码层标识 | `aic`（仓库、模块、CLI、API 路径） |
| 默认服务器 | `https://ivec-ai.com`（可在原生设置修改） |
| 默认工作区路径 | `/`（iOS `AppConfig.workspacePath`、HarmonyOS `WORKSPACE_PATH`、Android `WORKSPACE_PATH`） |

对外表述：**aic 是开源的 AI agent 引擎；ivec.ai 是官方托管服务与应用。**

| 端 / 形态 | 技术栈 | 本地设备执行端 | 工作区 Nearby 桥 | 当前定位 |
| --- | --- | --- | --- | --- |
| **iOS** | SwiftUI + WKWebView（iOS 17+） | 内嵌 JS Host（`exec_lang="js"`） | `nearby: true` | 完整原生壳 + 内嵌执行端；另有 Watch 附属端（非独立 Host） |
| **HarmonyOS** | Stage + ArkTS/ArkUI + ArkWeb（API 26） | 内嵌 JS Host（`exec_lang="js"`） | 工作区 `nearby` 未开放 | 完整原生壳 + 内嵌执行端（日历、受管 fs 等） |
| **Android** | Kotlin + WebView | 无内嵌 JS Host | 未声明 | 早期壳实现；尚未做本机 Gradle 构建与全流程验证，不承诺可发布 |
| **Apple Watch**（iOS 附属端） | watchOS 10+ 单 target | 无（直连平台 Realtime WS 做对话） | 无 | iPhone 附属对话端：不独立登录、不持有 refresh token、不作为平台 Host |

Watch 由 iPhone 持有登录态、Agent 列表与 realtime sessionID，启动对话时经 WatchConnectivity 获取当前 access token 与已准备好的会话后直连平台 WebSocket（音频不经 iPhone 中转；access token 只在 Watch 内存，续期回 iPhone 取新 token）。端内实现细节见 `mobile/ios/README.md`。

## 二、职责分层

### 平台 Web 负责

- Agent、会话、技能、文件、AIGC 等复杂业务界面与业务设置。
- 根据 `window.aicHost.capabilities` 决定原生入口显隐；无桥时保持纯 Web 行为。

### 原生壳负责

- 原生登录 / 注册 / 第三方授权与登录页协议勾选；原生设置和账户注销入口。
- access / refresh token 安全存储、singleflight 刷新与 Web Cookie 镜像。
- 工作区 WebView 容器、受信任 origin 校验、外部链接与加载/错误覆盖层。
- 设备级主题与语言偏好；内嵌 JS Host 的原生桥能力与生命周期（iOS / HarmonyOS）。

### 非目标

- 不引入 Flutter / React Native 等跨端 UI 框架，不共享原生 UI 代码；系统交互遵循各端习惯。
- 不让移动端假装成可靠后台常驻 Pod：JS Host 只承诺 App 存活且系统允许运行时的在线窗口；可靠长任务、定时任务由服务端调度兜底。

## 三、认证与登录流程

### 首次启动

`原生登录 / 注册 / 第三方授权（登录页勾选协议） → 壳保存 token → 镜像 Web Cookie → 加载平台工作区`

- 登录方式与协议清单来自后端公开配置（如 `GET /vb/api/config` 的 `auth.legal_documents` 等配置面）；未勾选协议不能提交登录或注册。
- 登录、Cookie 写入或凭据落盘失败必须显式报错，不进入“网页已登录但原生状态未知”的假成功。

### 密码与第三方登录

- 密码登录/注册使用安装包内打包的 OPAQUE WASM（iOS Bundle、HarmonyOS rawfile、Android assets）在本地完成密码学计算；原生网络层只调 `/vb/api/auth/password/login/begin|finish` 与 `/password/register/begin|finish`，不发送明文密码，也不从平台下载 WASM。
- 第三方授权支持 `redirect` 回跳，以及各端原生 `exchange`（如 iOS Apple 登录、HarmonyOS 华为账号 Account Kit）；提供商配置的 `client_type` 为 `app`，登录来源另用 `login_client_*` 前缀字段传递，避免与提供商 `client_type` 冲突。

### 登录来源字段

密码登录、验证码登录、注册等请求向 vbase 声明来源字段；`authorize`（query）与 `exchange`（body）因 `client_type` 已被占用而用 `login_client_` 前缀：

| 字段 | 含义 | 客户端取值 |
| --- | --- | --- |
| `client_id` / `login_client_id` | 每安装实例唯一的稳定来源标识 | `ios:` / `harmony:` 等前缀 + 本机持久化 UUID（编码由平台适配层约定） |
| `client_name` / `login_client_name` | 设备展示名 | 系统设备名 / 机型名 |
| `client_type` / `login_client_type` | 来源类型（非提供商类型） | 统一 `app` |
| `client_os` / `login_client_os` | 来源系统版本串 | 各端系统版本描述 |

`client_id` 必须每安装实例唯一，不能用固定常量（避免不同设备互顶会话）；具体会话复用与换代策略由服务端 vbase 决定，壳只如实声明来源。

### 后续启动与刷新

`读本地安全档案 → 检查 access 有效期（临期/过期先 refresh） → 同步最新 Web Cookie → 进入工作区`

- 原生壳是登录态唯一所有者；refresh 由壳内单一执行者（singleflight）完成，WebView 不与壳并发 refresh。
- refresh 请求带服务器一致的 `Origin`（平台对 refresh 强制同源）；原生 access/refresh 分条存储（避免单条 Asset Store SECRET 1024 字节上限）。
- 冷启动、切服和回前台遇到网络错误：保留档案并显示原生重试入口；只有服务端明确判定会话失效才回登录页。

## 四、原生设置与偏好

原生设置信息架构保持各端一致：

| 分组 | 内容 | 规则 |
| --- | --- | --- |
| 服务 | 当前服务器地址、最近使用列表（默认保留 8 个） | 切服只清理当前 Web Cookie 镜像并恢复目标服务器档案，不删旧服务器档案 |
| 外观 | 主题（`auto`/`light`/`dark`）、语言（`system`/`zh-CN`/`en-US`） | 与网页 `theme_*`/`locale_*` 完全等价，读写同一设备偏好 |
| 账户 | 当前账户、退出登录 | 本地设置不重复提供账户注销入口（由平台账户页承接）；需要验证码的注销接口由桥或平台页调用 |
| 系统权限 | iOS：麦克风、蓝牙、日历；鸿蒙：麦克风、日历 | 显示授权状态；未决定权限进页顺序申请一次（鸿蒙 `checkAccessTokenSync` 不区分未决定/拒绝，进页对未授予项请求一次），被拒后跳系统设置，App 回前台刷新状态 |
| 隐私 | 用户协议、隐私政策 | 打开平台法务静态页 |
| 关于 | 版本、开源地址、许可证 | — |

壳设置只管理壳、服务器、账户和系统偏好，不复制平台 Web 的业务设置页。文案统一取自 `client-bridge/l10n.json`。

## 五、工作区加载态与失败恢复

| 状态 | 展示 | 可用操作 |
| --- | --- | --- |
| 加载中 | 居中进度与 `workspace.loading` | `workspace.settings`（打开原生设置） |
| 加载失败 | `workspace.load_failed` 与原因 | 重试（主操作）/ 设置 / 退出登录 |
| 就绪 | 撤遮罩，网页接管 | — |

1. **加载超时 20 秒**：每次发起加载计时，超时按连不上服务器处理，原因走统一文案，不允许遮罩无限挂起。
2. **重试 = 重载当前标签地址**（当前/最后发起地址，回退初始地址），不回固定 `/`；失败面板只做覆盖层，不替换 `WorkspaceView`。Desktop 同样保持原 WebView 并按原地址退避重试（见 [client-bridge.md](client-bridge.md)「单标签会话与恢复」）。
3. **失败面板的「退出登录」只清本机登录态**（不请求服务端吊销，避免断网卡死）；原生设置页里的退出登录才走服务端会话吊销。
4. 页面内 JS 错误经 `page_error` 上报，以可关闭提示展示，不阻塞工作区。

## 六、生命周期与安全边界

1. token 不暴露给 Web JS；refresh token 不进入 WebView、URL、设备配置或日志。
2. 原生桥只注入/响应受信任平台完整 origin 的主框架；站外页面撤销桥能力，链接交系统浏览器。
3. 登出、注销、切账号必须清理对应 token、Cookie 与工作区状态并停止内嵌 JS Host（iOS/HarmonyOS）；切服只清当前 Web Cookie 镜像、保留目标服务器独立档案。
4. 切服/切账号采用代次或归属校验：旧服务器/旧账户的迟到异步响应不得写回新上下文（A → B → A 不串 Cookie/凭据）。
5. 内嵌 JS Host 与 App 同进程同生命周期：退后台挂起、App 被杀、断网即按普通 Host 离线处理（平台按 `last_seen` 新鲜度判离线），不伪造在线。
6. 设备凭证（`<host_id>.<四段 credential>`）是独立 Key：存 Keychain / Asset Store，按 `serverOrigin + uid` 归属隔离；不随用户登出自动吊销，过期或平台 Reset 时经一次强制 `Issue` 恢复（契约细节见 [mobile-host.md](mobile-host.md)）。
7. 系统权限（日历、蓝牙、麦克风等）除在功能实际使用时触发外，原生设置页「系统权限」分组也会对未决定项做一次集中申请并显示状态；拒绝后不再自动弹窗，只提供系统设置跳转。桥能力未实现时 `capabilities` 必须为 `false`，不静默假装成功。鸿蒙 ArkWeb 网页权限回调只对受信任平台 origin 放行已声明的麦克风资源，其余资源拒绝。

## 七、验收基线

发版前按目标端逐项留存真实构建与运行证据（模拟器或真机，不用交叉编译冒充）：

- **认证与壳**：首启协议 → 登录 → 工作区 → 原生设置全链路；强杀恢复、refresh 与 Cookie 同步、登出/注销/切服与 A→B→A 不串号；断网/坏地址/业务错误可见反馈；站外页面与 iframe 无桥能力。
- **桥与标签恢复**：`capabilities` 与实际可用方法一致；主题/语言三入口双向同步；冷启动恢复最后站内地址与 `sessionStorage` 工作副本；加载失败覆盖层不拆 WebView。
- **JS Host（iOS / HarmonyOS）**：登录后隐藏 WebView 上线为 `exec_lang="js"` 独立 Host；`exec` JS 脚本、`phone.*` 日程、`fs` 五动作可用；过期/鉴权失败触发一次强制 Issue 恢复而非死循环重连；登出即离线。
- **权限声明一致**：`Info.plist` / `module.json5` 声明的权限与真实功能一致（麦克风、蓝牙、日历等）；发布前确认仓库与构建产物不含私钥、证书口令或 Provisioning Profile。
