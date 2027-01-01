# `window.aicHost` 客户端桥契约

本文规定**平台工作区 WebView** 里的统一 App 能力桥 `window.aicHost`（版本 `1`）。

先分清三套互不替代的接口：

- `window.aicHost`（本文）：注入在**平台工作区 WebView** 主框架，供网页调用壳的认证、设置、文件与设备发现能力。
- `window.aicMobileHost`：iOS / HarmonyOS **隐藏 WebView** 里的移动端 JS Host 执行端控制接口，契约见 [mobile-host.md](mobile-host.md)。网页普通页面调不到它。
- `window.aicDesktop`：Desktop 专属管理/窗口桥（见文末「Desktop 专属桥」），不属于跨端 `aicHost` 方法集。

无 `window.aicHost` 即为普通浏览器环境，网页必须保持纯 Web 行为；有桥时必须按 `capabilities` 判断功能，不靠 UA、URL 或平台名猜测。

## 一、对象与调用约定

```js
window.aicHost = {
  version: 1,
  platform: 'desktop' | 'ios' | 'harmonyos' | 'android',
  host_id: '<常驻 host_id>',   // 可选；原生宿主常驻 Host ID（Desktop 登录后注入并随登录态更新；网页也可经桥查询）
  capabilities: { /* 能力名 -> boolean */ },
  preferences: { theme: 'auto' | 'light' | 'dark', locale: 'system' | 'zh-CN' | 'en-US' },
  call(method, params),   // 返回 Promise；业务/权限失败 reject
  on(event, handler),     // 返回 unsubscribe 函数
  off(event, handler),    // 移除 handler
  // 可选子对象，仅在对应能力开启且对象存在时使用：
  nearby: { scan, configure, detach },
  fs: { stat, list, ... },
}
```

- `call` 方法名使用 `^[a-z_]+$`（HarmonyOS 桥显式正则校验，其他端同样按此约定命名）。未支持的方法必须明确报错/reject，不静默返回成功。
- `preferences` 在 documentStart 同步注入，供网页在首帧前对齐主题/语言；运行期通过 `theme_get`/`locale_get` 校准、`theme_set`/`locale_set` 写入并订阅 `theme.changed`/`locale.changed`。
- 主题和语言是**设备级壳偏好**：原生设置、Web 设置和快捷入口读写同一份偏好；切服务器或切账号不清除。

## 二、各端 `capabilities` 真值表

下表按当前各端注入代码列出（未列出的键视为未声明 / 假）：

| capability | Desktop | iOS | HarmonyOS | Android |
| --- | :---: | :---: | :---: | :---: |
| `auth` | true | true | true | true |
| `settings` | true | true | true | false |
| `accountDelete` | false | true | true | true |
| `screenshot`（经 `aicHost.call`） | 未声明 | true | true | 未声明 |
| `theme` / `locale` | true | true | true | false |
| `pageStorage` | true | true | 未声明 | 未声明 |
| `nearby` | `BLESupported()` | true | 未声明 | 未声明 |
| `files` / `clipboard` / `notify` / `external` | true | false | false | false |
| `share` / `deeplink` | false | false | false | false |
| `uiBridge` | true（登录态常驻 host 启动后可用） | 未声明（尚未接入原生 UI 桥） | 未声明（尚未接入原生 UI 桥） | 未声明 |

注意 Desktop 原生截图不在 `window.aicHost.capabilities` 里：Desktop 由独立 `window.aicDesktop.screenshot()` 调 Go 侧主窗口 `CapturePage` 提供；iOS / HarmonyOS 则由 `aicHost.call('screenshot')` 提供。调用方应按平台客户端适配层判断入口。

### `host_id`、`uiBridge` 与界面命令落点（重要）

- **`capabilities.uiBridge === true` 表示原生宿主自带常驻 `host_id` 并负责把界面命令桥回当前工作区 WebView**。网页侧 `computeBrowserHostId` 见此标记为真时**不注册 `web_<32hex>` 临时浏览器 host**，也不重复声明 `rtc.in` 入向监听（避免与原生 Pod 抢同一条入向 offer）；否则纯 Web 浏览器才注册临时 `web_` host。
- **Desktop 链路**：原生 Go host 注册 vsh 根命令 `tabs` 和 `ui`（`tabs` 查 tab；`ui [--tab_id N] (--script '...' | --script - | --input JSON)` 执行 UI JS 脚本），通过 `UICommandHandler(ctx, UICommandRequest{Op, TabID, Script})` 在工作区 WebView 内调用统一桥 **`window.aicHost.ui.tabs(tabId)` / `window.aicHost.ui.exec(tabId, script)`**。回调表 `window.aicHost.ui = { tabs, exec }` 由平台前端 `ui/assets/libs/host_runtime.js` 注册，底层统一发给 SharedWorker（`web_host.js`）按 `tab_id` 路由到目标 tab 执行页面脚本（MyGo `EvalContext` 等待 Promise settle）。Desktop 的 `ui` 根命令执行端要求用户已登录（会话票据模式启动 host）；未登录/登出时 `uiHandler` 不可用会明确报错。
- **`window.aicHost.host_id`**：Desktop `bridge.go`/`bridge.js` 在脚本模板中注入 `__HOST_ID__` 占位符，并在登录态变化（常驻 host 启动/停止）时向工作区推送更新后的 `host_id`。网页也可通过 `nc.getHostInfo()` 获取当前本地宿主 `hostId`（Web 临时 host 或原生常驻 host_id）。

## 三、`call` 方法面

下表列出协议方法与真实支持端；标了可选参数的可省略。返回结果均不含登录 refresh token 或设备凭证第 4 段 secret。

| method | params | result / 说明 | 支持端 |
| --- | --- | --- | --- |
| `app_info` | 无 | `{version, platform, build}`（Desktop 另带 `nearby_server_origin` 建议值） | Desktop / iOS / HarmonyOS / Android |
| `auth_state` | 无 | `{signedIn, user?, expiresAt?}`，不含 token | 四端 |
| `auth_refresh` | 无 | 触发宿主 singleflight 刷新并同步 Cookie。Desktop 失败不 reject，回 `{signedIn:false, refreshFailed:true, error}` | 四端 |
| `auth_sign_out` | 无 | 登出、清本机凭据并回原生登录页 | 四端 |
| `auth_open_login` | 无 | 请求恢复登录或回原生登录页；HarmonyOS 若本地仍 signedIn 会先尝试一次 refresh | 四端 |
| `account_delete` | `{code_type?, code?}` | 注销账号；启用邮件/短信验证时需 `delete_account` 验证码 | iOS / HarmonyOS / Android（Desktop 走平台账户页） |
| `settings_open` | 无 | 打开原生设置 | Desktop / iOS / HarmonyOS |
| `screenshot` | 无 | 捕获工作区 WebView，返回 PNG data URL 与尺寸（iOS `takeSnapshot`，HarmonyOS surface PixelMap） | iOS / HarmonyOS |
| `theme_get` / `locale_get` | 无 | `{value}` | Desktop / iOS / HarmonyOS |
| `theme_set` / `locale_set` | `{value}` | `{value}`；值域白名单（theme：`auto/light/dark`，locale：`system/zh-CN/en-US`），非法值拒绝 | Desktop / iOS / HarmonyOS |
| `page_error` | `{message, ...}` | `{ok:true}`；网页错误上报给壳做非阻塞提示 | 四端 |
| `tab_session_save` | `{url, session}` | `{ok}`；由壳注入的标签监听脚本调用，网页业务一般不直接调用 | Desktop / iOS / HarmonyOS |
| `external_open` | `{url}` | `{ok}`，交系统打开外部链接 | Desktop |
| `host_tool_exec` | `{target, script, workdir?, stdin?, timeout_ms?, nosandbox?}` | `{result:{content, attrs}}` 或 `{fault}`：交给本机 Go `Client.CallHost`，自调本地 `HandleTool` 直执、远端由 Go 发起 `aic_rtc/1`；不经 HTTP proxy | Desktop |
| `host_stream_open` / `host_stream_send` / `host_stream_close` | open `{target, command, name}` → `{id}`；send `{id, data(base64)}` → `{ok}`；close `{id}` → `{ok}` | 调 `Client.OpenHostStream`（自调本机 loopback TCP 直连，远端走 WebRTC 流通道）；下行字节经定向事件 `host.stream`（`{id, data(base64), done?, error?}`，`EmitPage` 只发本页）推回 | Desktop |
| `clipboard_write` / `clipboard_read` | write `{text}` | write `{ok}`；read `{text}` | Desktop |
| `files_pick` | `{accept?, multiple?}` | 原生文件选择结果（文件引用/内容句柄） | Desktop |
| `files_save` | `{name, mime, source}` | `{ok, ...}`，导出文件 | Desktop |
| `notify` | `{title, body?}` | `{ok}`，本地通知 | Desktop |
| `nearby_scan` | `{timeout?}`（秒，默认 5） | 扫描结果列表 | Desktop（`nearby=true` 时）、iOS |
| `nearby_configure` | `{discovery_id, transport?, device_uuid?, name?, mode?, server_origin, network?}` | direct 配置结果（**DTO 不含 Credential**）；`mode:"attached"` 当前拒绝 | Desktop（`nearby=true` 时）、iOS |
| `nearby_detach` | `{host_id}` | `{ok}` / 分离结果 | Desktop（`nearby=true` 时）、iOS |

Desktop 与 iOS 还额外提供语法糖子对象：

- `aicHost.nearby.scan(timeout)`、`aicHost.nearby.configure(params)`、`aicHost.nearby.detach(hostID)`（iOS `detach` 包装传 `{host_id}`）——等价调用上表 `nearby_*`。
- `nearby_configure` 的 direct 流程与 `server_origin`、Wi-Fi 参数细节见 [nearby.md](nearby.md)。

## 四、原生 page 存储（`aicHost.fs`）

当 `capabilities.pageStorage === true` 时，网页 `/fs/page` 的原生 provider 通过 `aicHost.fs` 读写壳提供的本地空间（与 `files` 能力相互独立）：

| `aicHost.fs` 方法 | 参数 | 结果 |
| --- | --- | --- |
| `stat` | `path` | `{kind: 'file'\|'directory'\|'none', size?, mtime?}` |
| `list` | `path` | `{items: [{name, kind, size?, mtime?}]}` |
| `mkdir` / `create_file` / `remove` | `path` | `{ok}`（`create_file` 不截断已有文件；`remove` 删文件或空目录） |
| `read_chunk` | `path, offset, length` | `{data, size, mtime}`（base64 分块读） |
| `begin_write` | `path` | `{id}`（同目录临时写入句柄） |
| `write_chunk` | `id, data` | `{ok}`（追加 base64 块） |
| `commit_write` / `abort_write` | `id` | `{ok}`（提交原子替换 / 中止保留旧文件） |

约束：

- 只接受 `/` 开头的 page 逻辑路径，拒绝 `.` / `..` / NUL 与符号链接逃逸，不向网页暴露原生绝对路径或 `file://`。分块大小上限与 `PageFS` 前端契约一致。
- 该空间是**设备级本地空间**，不按服务器或 uid 分目录，切服/切账号不迁移不删除。物理根：Desktop = `<状态根>/page_storage/`（默认 `~/.aic/page_storage/`）；iOS = App 沙盒 `Library/Application Support/page_storage/`。未声明 `pageStorage` 的端走 Web OPFS 路径。
- 原生 `pageStorage` 调用失败显式报错，不静默回退 OPFS 造成双写分叉。

## 五、事件

事件名使用点分层级，`on(event, handler)` 返回取消订阅函数（与 `off(event, handler)` 等价）。协议事件词汇表：

| event | payload | 说明 |
| --- | --- | --- |
| `auth.changed` | `{signedIn, user?, ...}` | 登录态变化（iOS、HarmonyOS 有主动广播；Desktop 登录切换通过工作区导航/重载同步） |
| `server.changed` | `{server}` | 服务地址变化（HarmonyOS 等壳在切服时发出） |
| `theme.changed` / `locale.changed` | `{value}` | 设备级偏好变化；Desktop `bridge.js` 订阅 Go 广播转发，iOS/HarmonyOS 同语义 |
| `navigate` | `{path}` | 请求网页跳转站内路径（iOS 等壳在收到深链/通知导航时发出） |

注意：**并非每端都会广播表中的每个事件**。调用方必须处理「冷启动/切服/重连后主动重读 `auth_state`、`preferences` 与页面数据」，不能只靠事件驱动状态收敛。

## 六、单标签会话与恢复

Desktop、iOS、HarmonyOS 的工作区 WebView 等价浏览器的一个标签：

- **存活期不拆**：token 刷新遇到网络/5xx 失败、页面加载失败或前台恢复失败时，错误/重试面板只做覆盖层，不卸载 `WorkspaceView`；重试加载当前/最后发起地址，不固定跳 `/`（初始认证恢复尚未成功前的门禁除外）。
- **冷启动恢复**：新建 WebView 时恢复同一标签的最后站内地址（`pathname + search + hash`）和 `sessionStorage["aic.profile.session"]`（Profile 选择与未保存布局工作副本）。注入脚本在页面脚本前同步写回 `sessionStorage`，且仅在当前 URL 与存档地址一致、该 origin 尚无同名键时写入一次。
- **保存与隔离**：壳内注入脚本监听 `history.pushState/replaceState`、`popstate`、`hashchange`、`sessionStorage` 对应键变化及 `pagehide`，防抖（Desktop 150ms）调用 `tab_session_save`。原生侧 `uid` 取当前原生登录态（不信任页面自报 uid），校验地址为本服务器相对站内路径（拒绝 `//`、`/login`、`/logout`、`/vb/*`）且会话 JSON 为 `v:1`。按服务器 origin 分键持久化；登出或换号后不匹配不恢复，登出清除当前服务器存档。
- **存储落点**：Desktop = `<状态根>/tab_sessions.json`；iOS = `UserDefaults`（按 canonical origin 分键）；HarmonyOS = Preferences `ivec_ai_tab_session`。正式 Profile 档只由用户显式保存写 UFS，标签会话不写正式档。

## 七、认证、origin 与 l10n 边界

1. **Host 身份与寻址**：真实 `host.id` 是 36 位完整 ID；只有 AI `fs`/`exec` 的 `_host` 使用 4 位短引用（按会话 owner uid 解析）。`device_uuid` 只是创建/复用 Host 的参考元数据，不是秘密、不签发权限。
2. **登录态与设备凭证（Desktop 已切会话票据，移动端仍为静态 Key）**：原生壳是 access/refresh token 所有者，Cookie（HttpOnly `vb_access`）只是镜像。
   - **Desktop**：登录态下**不再通过 `/api/link/issue` 为本机 Issue 静态 Key**；改为 `EnsureHostOnly`（`POST /api/link/ensure`）确保常驻 `host_id` 存在，每次连接直接读取进程内登录态缓存的原生 `vb_access` access JWT 作为 NATS CONNECT `auth_token`（不再经 `connect-ticket`/`u2.` 换票，工具信封免 HMAC）。登出时清除内存 `SessionAuth` provider 并停止本机 host；设备 Key 不在登出时吊销平台存量绑定。细节见 [interaction-exec.md](../architecture/interaction-exec.md) 与 `aic/docs/reference/nats.md`。
   - **iOS / HarmonyOS / ESP32（当前实现）**：仍通过 `/api/link/ensure` + `/api/link/issue` 获取静态设备 Key（`<host_id>.<四段 credential>`），以 HMAC 签名接入新 `hdn`/`hup` subject；Cookie 票据接入原生壳仍属后续工作。
3. **凭据不上桥**：网页不通过 `aicHost` 接收或上传长期 token/refresh token，也不调用已删除的 `auth_set_token`。`Issue` 签发的完整设备凭证只在原生网络层与安全存储间流转（原生登录绑定 Cookie 会话除外）。
4. **只信受信任 origin 的主框架**：桥只注入并响应平台服务器完整 origin（scheme + host + port，含路径部署校验）的主框架调用；iframe 或站外页面直接发原生消息会被拒绝。跳转外部不可信页面不携带桥能力。
5. **文案单一源**：原生壳共享文案统一来自 `client-bridge/l10n.json`（构建或运行期打包/读取），各端不维护第二份手工文案表；网页无桥时使用平台自身的语言包。

## 八、Desktop 专属桥（`window.aicDesktop`，非跨端契约）

Desktop 在 `window.aicHost` 之外注入 `window.aicDesktop`，供桌面窗口/本地执行层管理使用：

- 标记：`isDesktop: true`、`sessionAuth: true`。
- 窗口控制：`minimise()`、`maximise()`、`close()`、`fullscreen()`、`restore()`。
- 截图与外部打开：`screenshot()`（`Desktop.Screenshot` 原生捕获）、`openExternal(url)`。
- 本地配置与状态：`getConfig()`、`setConfig(config)`、`getStatus()`、`getLog()`。
- 执行层控制：`start()`、`stop()`。

网页调用前应先判断 `window.aicDesktop?.xxx` 是否存在；移动端与普通浏览器没有该对象。
