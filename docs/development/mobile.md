# 统一移动端设计

> 状态：2026-12-03 定稿，实施中。
> 本文统一 iOS / Android / HarmonyOS 的产品形态、职责边界、实施顺序与验收标准；`window.aicHost`、设备接入和原生认证的协议细节以 [client-bridge.md](client-bridge.md) 为准，本文不另立协议。
> 签名与发布材料见 [mobile-signing.md](mobile-signing.md)；未完成事项同步登记在 [todo.md](todo.md)。

## 一、冻结项与当前进度

移动客户端软件著作权已下证。三端继续冻结以下对外标识，不因工程重构改变：

- 应用名：`ivec ai`；品牌与域名写作 `ivec.ai`。
- 包名 / Bundle ID：`com.ivec.ai`。
- 代码层引擎代号：`aic`。
- 默认官方工作区：`https://ivec-ai.com/u`，允许用户在原生设置中修改服务器地址。

| 端 | 已落地 | 验证状态 | 主要缺口 |
| --- | --- | --- | --- |
| iOS | 原生登录 / 注册 / 验证码与第三方授权（含 Apple 原生 exchange + 服务端 nonce）、Keychain 登录档案、Cookie 镜像、singleflight 刷新、WKWebView 工作区、首启协议、完整设置、退出登录、`aicHost` 认证桥（认证 / 账户 / 设置 / pageStorage / 主题 / 语言）；服务器身份统一按完整 origin 隔离，桥校验主框架与实际调用 origin；**Watch 附属端**（`mobile/ios/IvecWatch`，watchOS 10+ 单 target） | 2026-12-05 全量 Swift 类型检查、完整 Xcode Debug 模拟器构建、安装与启动通过；干净模拟器验证首启协议先于登录；17 项 origin / 档案隔离回归、8 项 PageStorage 真实目录测试通过；新增 `test-preferences.sh`（75 项偏好 / 桥快照 / 双向事件断言）与 `test-watch.sh` 契约回归脚本 | 登录 / 刷新 / 账户切换全流程与真机验收；Watch 真机验收；文件、分享、剪贴板、通知、深链；TestFlight / App Store 发布收尾 |
| Android | Kotlin 原生登录、Keystore 加密登录档案、认证管理器、WebView 工作区、`aicHost` 第一版；桥能力与登录来源声明（`client_*` / `login_client_*`）已对齐 vbase v1.8.9 | **尚未经过 Gradle 构建验证**，不能视为可运行版本 | 先完成构建；再补协议同意、完整设置、验证码 / 第三方登录及阶段 6 能力 |
| HarmonyOS | API 26 ArkTS 工程、首启协议、密码 / 验证码 / redirect 第三方登录、**华为账号登录（Account Kit exchange + 服务端 nonce）**、Asset Store 档案、Cookie 同步、singleflight 刷新、设置、ArkWeb 工作区与 `aicHost`（含设备级主题 / 语言偏好）；新增手工签名安装脚本 `scripts/sign-install.sh` | 2026-12-05 Debug / Release 未签名 HAP 均复验构建成功，偏好 9 项 node 测试通过；ArkTS 零错误、既有静态检查警告仍在；未做模拟器 / 真机验收 | 阶段 6 能力、signed.app、设备全流程（含华为登录真机）与 AGC 发布 |

iOS 的 Watch 附属端不是第四个端，也不独立登录：iPhone 持有登录态、Agent 列表与 realtime sessionID，Watch 启动对话时经 WatchConnectivity 取当前 access token 与已准备好的会话后直连平台 WebSocket（音频不经 iPhone 中转）；refresh token 永不下发，access token 只在 Watch 内存。端内事实见 [../../mobile/ios/README.md](../../mobile/ios/README.md)。

iOS 登录态持久化已针对模拟器未签名导致 Keychain `-34018` 的根因完成修复：Debug 恢复 ad-hoc 签名，Debug / Release 共用 entitlements，Keychain 写失败显式报错。Keychain 档案键使用完整 origin，不再混用同主机不同端口。完整构建与首启冒烟不能替代登录全流程和设备验收。

## 二、目标与非目标

### 目标

1. 三端共用一套产品流程、认证语义、`aicHost` 协议、文案来源和验收矩阵。
2. 工作区复用平台 Web；登录、协议、设置、账户和系统能力由原生壳承接。
3. 原生壳保持薄而明确：不复制平台业务，不伪造后台常驻能力。
4. 各端按能力探测接入功能，未实现的能力明确为 `false`，不静默假装成功。
5. iOS 作为现有参考实现，Android 先补齐对等能力，HarmonyOS 按同一契约实施。

### 非目标

- 不引入 Flutter、React Native 或自研跨端 UI 抽象层。
- 不共享原生 UI 代码，不追求三端像素级一致而牺牲系统交互习惯。
- 不让移动端承担可靠的后台常驻守护进程、定时器或长任务调度。移动端本地执行端是内嵌在壳内的 JS Host（与 App 同进程同生命周期，契约见 `../reference/mobile-host.md`），只承诺 App 存活且系统允许时的在线窗口。
- 不为第一版引入远程厂商推送、复杂设计 token 代码生成或第二套文案表。

## 三、总体架构

```text
┌──────────────── 三端共用 ────────────────┐
│ 平台 Web 工作区：Agent / 会话 / 技能 / 文件 │
│ window.aicHost：方法、事件、capabilities   │
│ client-bridge/l10n.json：原生壳统一文案     │
│ 品牌资产与统一验收矩阵                     │
└──────────────────┬───────────────────────┘
                   │
        ┌──────────┼──────────┐
        │          │          │
   iOS 原生壳  Android 原生壳  HarmonyOS 原生壳
   SwiftUI     Kotlin/View    ArkTS/ArkUI
   WKWebView   WebView        ArkWeb
   Keychain    Keystore       系统安全存储
        │          │          │
        └──────────┼──────────┘
                   │
             ivec.ai 平台服务
```

### 平台 Web 负责

- Agent、会话、技能、文件和工作区内的全部复杂业务界面。
- 根据 `window.aicHost.capabilities` 决定原生入口显隐；无桥时保持纯 Web 行为。
- 只通过统一桥调用原生能力，不直接依赖各端私有消息通道。

### 原生壳负责

- 原生登录 / 注册 / 第三方授权（含登录页协议勾选）、设置和账户注销。
- access / refresh token 的安全保存、singleflight 刷新和 Web Cookie 镜像。
- 工作区容器、受信任 origin 判断、外部链接和页面错误反馈。
- 文件、分享、剪贴板、通知、深链、主题和语言等系统能力。

三端共享文案与品牌资产，但原生界面分别使用平台工具链实现。视觉层级、信息架构和操作流程统一，返回手势、文件选择器、分享面板等遵循系统习惯。

## 四、统一产品流程

### 首次启动

```text
原生登录 / 注册 / 第三方授权（在登录页勾选协议）
  → 原生壳取得并安全保存 token
  → 同步 Web Cookie
  → 加载平台工作区
```

协议清单与登录方式由后端配置决定。登录页展示协议勾选，未同意时不能提交登录或注册；登录、Cookie 写入或档案保存失败必须显式报错，不进入假登录状态。

### 后续启动

```text
读取加密登录档案
  → 必要时由原生壳统一刷新
  → 同步最新 Web Cookie
  → 直接进入工作区
```

原生壳是登录态唯一所有者。Web Cookie 只是网页请求的镜像，网页不持有 refresh token，也不与原生壳并发刷新。
冷启动、切服和回到前台时必须先检查 access 有效期；临期或过期则先 refresh，成功后才允许工作区加载。网络错误保留档案并显示原生重试入口，只有服务端明确判定会话失效才回登录页。

### 登录来源声明

密码登录与注册在 Desktop、iOS、Android、HarmonyOS 均使用各自安装包内的 OPAQUE WASM；WebView 只做本地密码学计算，原生网络层只调用 `/vb/api/auth/password/login/begin|finish` 与 `/password/register/begin|finish`，不发送明文密码，也不从平台下载 WASM 或桥接代码。

密码登录、验证码登录、注册与 `POST /api/keys` 向 vbase 声明登录来源四件套；第三方 authorize（query）与 exchange（body）因 `client_type` 已被提供商配置占用，改用 `login_client_` 前缀的同名字段：

| 字段 | 含义 | 三端取值 |
|---|---|---|
| `client_id` | 稳定来源标识，每安装实例唯一 | `ios:` / `harmony:` / `android:` + 本机持久化 UUID |
| `client_name` | 展示名，设备列表显示 | 系统设备名 / 机型名（Android 拿不到机型时回退 `Android`） |
| `client_type` | 客户端类型，只用于展示与统计 | 统一 `app` |
| `client_os` | 客户端系统，只用于展示与统计 | iOS 取系统版本串；Android 取 `Android <系统版本>`；HarmonyOS 取 `osFullName`，拿不到回退 `HarmonyOS` |

服务端按 (用户, client_id) 复用同一行会话凭据：同一台设备重复登录是「换代」（旧 token 失效），不同设备各占一行。**`client_id` 必须每安装实例唯一**：写成常量会让一台设备登录顶掉另一台（旧 access / refresh token 立即失效）。`client_id` 超 64 字节直接被拒；其余字段服务端不做枚举校验，超长按列宽截断。

三方登录的提供商 `client_type` 是另一套取值（`web` / `app` / `embedded_web` / `miniapp`），移动端必须保持 `app`；登录来源在三方接口上叫 `login_client_type`。

### 设置

三端设置信息架构保持一致：

- 服务：平台服务器地址与最近使用列表；切换只清理当前 Web Cookie 镜像并恢复目标服务器档案，不删除旧服务器登录档案。
- 外观：跟随系统 / 浅色 / 深色。
- 语言：跟随系统 / 中文 / English。
- 账户：当前账户、登出；注销账户由平台账户页承接，不在本地设置重复提供入口。
- 隐私：用户协议、隐私政策。
- 关于：版本、开源地址、许可证。

工作区仍由平台 Web 提供自己的业务设置；原生设置只管理壳、服务器、账户与系统偏好，不复制平台设置页。主题与界面语言例外地同时出现在原生设置、Web 设置和 Web 快捷入口中：这些入口完全等价，读写同一份设备级壳偏好并双向同步，不分“内部值”和“外部值”。

### 工作区加载态（2026-12-06 定，两端一致）

服务器不可达时网页加载不出来，网页里的设置入口也就不存在，所以壳必须自己留出口。三态与按钮层级两端相同：

| 状态 | 展示 | 操作 |
| --- | --- | --- |
| 加载中 | 居中进度 + `workspace.loading` | `workspace.settings`（打开原生设置） |
| 加载失败 | `workspace.load_failed` + 原因 | `common.retry`（主操作）/ `workspace.settings` / `settings.sign_out` |
| 就绪 | 撤遮罩，网页自己接管 | — |

规则：

1. **加载超时 20 秒**：从每次发起加载起算，页面开始 / 结束 / 出错都会清掉或重置计时；超时按“连不上服务器”处理，原因用 `native.network_error`。不允许遮罩无限期挂着。
2. **重试 = 重载当前标签地址**（取 WebView 当前/最后发起地址，回退初始标签地址），不回固定 `/`。工作区 WebView 一旦打开过，加载失败与前台恢复失败面板都只做覆盖层，不替换/卸载 `WorkspaceView`；冷启动首次认证恢复尚未成功前仍由外层门禁拦截，不提前加载网页。
3. **新 WebView 冷启动恢复标签会话**：原生按服务器 origin + uid 读取最后站内地址与 `sessionStorage["aic.profile.session"]`，首个文档直接加载该地址并由 documentStart 注入脚本写回 sessionStorage；语义与浏览器「恢复旧标签」一致。正式 Profile 档与 `sessionStorage` 规则均不改。
4. **失败面板的「退出登录」只清本机登录态**（`signOutLocally`），不请求服务端吊销，避免被断网卡住；设置页里的退出登录仍走服务端吊销。
5. **页面内 JS 报错不阻塞工作区**：走 `page_error` 桥方法，两端都用顶部可关闭的错误条展示。


## 五、统一能力面

网页只根据 `capabilities` 使用能力，不通过 UA、URL 或平台名称猜测。协议方法、参数和事件以 [client-bridge.md](client-bridge.md) 第七节为准。

| 优先级 | 能力 | 统一目标 |
| --- | --- | --- |
| P0 | `app_info`、`auth_*`、`account_delete`、`settings_open`、`page_error` | 三端认证、错误、账户与原生设置入口语义一致 |
| P0 | 协议同意、设置、服务器地址 | 三端原生流程一致 |
| P1 | `files_pick` / `files_save` | 会话附件与成果导出，使用系统文件选择器 |
| P1 | `share` / `clipboard_*` / `external_open` | 系统分享、复制和外部链接 |
| P1 | `theme_*` / `locale_*` | 原生壳与网页偏好一致；iOS / HarmonyOS 已落地，Android 待跟进 |
| P2 | `deeplink_open` / `navigate` | 邮件、分享链接唤起指定工作区页面 |
| P2 | `notify` | 第一版只接本地通知；远程厂商推送另行设计 |

第一批阶段 6 按纵向能力切片实施：**文件导入 / 导出 → 分享 → 剪贴板 → 外部链接**。每项同时完成网页接入、iOS、Android 和验收，避免只实现桥方法而没有真实业务入口。HarmonyOS 在 P0 骨架可运行后跟随同一批能力。

## 六、平台实现映射

| 层 | iOS | Android | HarmonyOS |
| --- | --- | --- | --- |
| 原生 UI | SwiftUI | Kotlin + 现有 View / Material 体系 | ArkTS + ArkUI |
| 工作区 | WKWebView | Android WebView | ArkWeb |
| 凭据 | Keychain | Keystore 加密档案 | 系统安全存储加密档案 |
| 网络与 Cookie | 原生认证管理器 + WKHTTPCookieStore | 原生认证管理器 + CookieManager | 原生认证管理器 + ArkWeb Cookie 管理 |
| 文件 | UIDocumentPicker | Storage Access Framework | 系统文件选择器 |
| 分享 | UIActivityViewController | Intent | 系统分享能力 |
| 通知 | UNUserNotificationCenter | 系统通知 | 系统通知 |

Android 不为统一 UI 而迁移到另一套工具包；先沿用当前代码结构完成构建和功能闭环。HarmonyOS 的具体系统 API 在创建工程时按目标 DevEco / SDK 版本核定，不在设计阶段虚构兼容性。

## 七、生命周期与安全边界

1. token 不暴露给 Web JS；refresh token 不进入 WebView、URL 或日志。
2. 原生桥只注入受信任平台 origin；站外页面撤销桥能力，链接交给系统浏览器。
3. 登出、注销和切换账户必须清理对应 token、Cookie 与网页登录态；切换服务器只清理当前 Web 镜像，旧服务器档案保留，切回时恢复。
4. A → B → A 账户或服务器切换不得串用 Cookie 或登录档案；旧服务器的异步认证响应不得写回新服务器。
5. App 进后台、被系统杀死、断网均为正常生命周期；内嵌 JS Host 执行端随 App 进入不可用时按普通 Host 离线处理，不承诺后台 NATS 长连接或本地定时任务继续运行。
6. 长任务、定时任务和可靠提醒由服务端调度兜底。
7. 文件、通知等系统权限按实际使用触发，不在首启一次性索取。

## 八、实施顺序

### A. 契约与文档冻结

统一产品流程、能力矩阵、错误文案和验收用例；校正三端 README 与阶段状态。协议形状不因新增 HarmonyOS 而改变。

### B. Android 构建与 iOS 对等

1. 配置 Android SDK，先跑通 `assembleDebug`。
2. 修复真实编译与启动问题。
3. 补协议同意、完整设置、验证码与第三方登录。
4. 验证冷启动登录态、刷新、登出、注销和 A → B → A 账户切换。

### C. iOS / Android 阶段 6

按 P1 能力纵向切片完成文件、分享、剪贴板、外部链接，再接主题与语言。同步完成 iOS 模拟器登录全流程和真机验收，文件与分享同时用于降低 App Store「纯 WebView 壳」审核风险。2026-12-05 已完成完整 Debug 构建与安装启动冒烟；协议同意由登录页勾选承接。

### D. HarmonyOS 骨架与能力对齐

契约冻结后即可与 B / C 并行，不等 iOS 上架：

1. 创建 Stage 模型 ArkTS 工程。
2. 完成原生登录、安全档案、Cookie 同步和 `aicHost`。
3. 完成协议、设置与工作区。
4. 对齐阶段 6 能力并验证签名和发布构建。

2026-12-04 已落地前三项的 P0 代码，并完成 Debug / Release 未签名 HAP 构建；2026-12-05 两种模式复验成功。设备验收、signed.app 和阶段 6 仍待做。

### E. 发布收尾

三端分别完成商店素材、隐私问卷、演示账号、签名、备案信息回填和发布前检查。软著下证不等于已完成 App Store、应用市场或 AGC 发布。

## 九、统一验收矩阵

### P0 认证与壳

- 首次启动：同意协议 → 登录 → 工作区 → 设置全流程可达。
- 密码、验证码和第三方授权按后端配置正确显示；取消授权有明确反馈。
- 登录成功后强杀重启仍保持登录；refresh 失败回到原生登录页，不出现空白页。
- WebView 与原生壳不会并发 refresh；刷新后 Cookie 与原生档案同步。
- 登出、注销、切换服务器和 A → B → A 账户切换不串号。
- 服务地址错误、无网络、接口业务错误均有可见反馈。
- 站外页面无 `aicHost`，纯 Web 无桥时行为不变。

### P1 原生能力

- 会话附件可以选择、上传并取消；成果可以导出并由用户选择保存位置。
- 文本、链接和成果可调用系统分享；复制成功与失败均有真实结果。
- 外部链接进入系统浏览器，返回后工作区状态不丢失。
- 浅色 / 深色、中文 / English 在原生壳与网页间一致。

### 生命周期与发布

- 前后台切换、进程被杀、断网恢复不会制造重复登录或假在线状态。
- 横竖屏、动态字体、深色模式和无网络降级按端验收。
- iOS 完整 Xcode 构建与真机、Android Gradle 构建与真机 / 模拟器、HarmonyOS DevEco 构建与真机分别留存结果。
- 发布前确认仓库不含私钥、证书口令或 Provisioning Profile。

## 十、文档职责

- [client-bridge.md](client-bridge.md)：统一桥、认证、设备接入的现行协议与阶段实施记录。
- 本文：移动端产品形态、平台映射、实施顺序与验收标准。
- [../../mobile/README.md](../../mobile/README.md)：三端入口、冻结标识与当前状态摘要。
- 各端 `README.md`：构建方法、目录和端内事实，不复制整份统一设计。
- [todo.md](todo.md)：只保留未完成事项；实现完成后更新状态并移除对应待办。
