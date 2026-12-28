# 移动端 JS Host 执行端与原生桥契约

适用端：iOS（WKWebView）与 HarmonyOS（ArkWeb）。Android 不在本期范围。
本文件是移动端本地执行端的唯一契约源；JS 包内的 `mobile/host-runtime/README.md` 只讲打包与测试。

## 一、定位与架构

- 移动端是真实物理 Host：36 位 `host_id`、`hosts_nats/3`、`exec`/`fs`/`cancel` 动作、K_tool HMAC-SHA256 签名验签、caps v2 与 presence 心跳。
- **执行器与壳同进程、同生命周期**（参考 Desktop 内嵌执行层，区别只是可用窗口）：由壳持有一个**独立的隐藏 WebView**（不是工作区 WebView，不加载平台页面，使用无持久 Cookie 的存储配置），生命周期归壳（登录/恢复 ready 后启动，登出/切服/换号停止）。不启动独立守护进程、不监听本地端口。
- 隐藏 WebView 加载安装包内的单文件 `mobile-host.html`（内联 IIFE JS，内嵌 `nats-core` 浏览器客户端 `wsconnect` 与 `quickjs-emscripten` 单文件 WASM 变体，**不发任何外部脚本/模块/WASM 网络请求**）。
- `exec.script` 是一段 **JS async 函数体**，在每次调用新建的 **QuickJS WASM Runtime + Context** 中执行（内存 64MiB / 栈 512KiB 上限 + interrupt handler 超时/取消）。沙箱内无 DOM、无 fetch、无 WebSocket、无宿主对象引用；只有注入的 JSON 桥函数。
- 退后台被系统挂起、App 被杀或断网即离线（复用平台 40s `last_seen` 新鲜度判定与 `$SYS` 断连即离线），不伪造在线或后台定时能力。可靠后台调度仍以服务端任务兜底。
- caps 声明：
  - `tool_protocols: ["hosts_nats/3"]`（不启用 RTC 直连）
  - `exec_lang: "js"`（`protocol.Caps.ExecLang` 新增可选字段，缺省/空 = `"vsh"`，存量 Pod 零变化）
  - `device_type: "ios"` 或 `"harmonyos"`，`client_version` 为 App 自报版本（原样入库展示，平台不校验格式）
  - `fs.actions: ["read","write","edit","ls","rg"]`（启用 fs 时）
  - **不声明 `Mgmt`**（不开启 `/api/hosts/{id}/proxy` HTTP 文件代理；AI `exec`/`fs` 走标准 NATS `hosts_nats/3`）
- 平台侧表现：
  - `host_list` 的 `caps` 列对 JS Host 显示 `fs,exec[js]`（不虚报 `commands/bg/grant/skill/mcp`），`type` 列显示 `ios`/`harmonyos`。
  - **接入协议版本在 CONNECT 声明并鉴权拒连**：JS 客户端 `wsconnect` 的 `name` 传 `connectClientName(hostID)`（形如 `aic/1/<host_id>`，对应 `protocol.ConnectProtocolVersion = "1"`）；`natsauth.authorizeDeviceKey` 在请求连接权限（鉴权）阶段校验，协议版本不符直接拒连，不进入 caps 阶段。平台不再做 `MinPodVersion`/客户端版本门禁，`client_version` 原样写入 `hosts.version` 展示。
  - `exec` 工具预检与执行：`ExecLang(hostID)=="js"` 时跳过 vsh `execution.Analyze`（JS 方言无脚本内 `grant` 命令），`Preflight` 与 `Run` 均拒绝 `nosandbox:true`。`exec.Spec` 与 `script`/`stdin` schema 已说明 `exec[js]` 脚本形态。
  - 身份注入：`AIC_USERID` / `AIC_SESSIONID` / `AIC_STDIN` 为沙箱内字符串常量，来自已认证签名信封（非脚本参数）。

## 二、原生壳职责（Swift / ArkTS）

1. 持久化每安装实例唯一的 `deviceUUID`（UUID 字符串），按 `serverOrigin + uid` 在 Keychain / Asset Store 存独立设备凭证 composite（`<36位host_id>.<4段credential>`）。iOS / HarmonyOS 内嵌 JS Host 是**顶级 Host**，各自有自己的 Key 与 NATS 连接。
2. 原生侧先调 `POST <serverOrigin>/api/nc/ensure`，按需再调 `POST <serverOrigin>/api/nc/issue`：
   - Header：`Authorization: Bearer <auth.accessToken()>`（用户登录 access token **只在原生网络层使用，绝不传进 WebView**）、`Origin: <serverOrigin>`、`Content-Type: application/json`。
   - Ensure Body：`{device_uuid, name, type: "app", os: "ios"|"harmonyos", parent_host_id: ""}`（只创建/复用 Host，不含 `credential`/`client_id`/`lifetime_seconds`）；响应 `{host_id, host_ref, uid}`。
   - 若本地已有 `host_id`、`uid` 均匹配且 JWT `exp` 未到期（含 60s 余量）的 composite，**直接复用本地凭证，不重复 Issue**。否则调 Issue，Body `{host_id, ttl_seconds: 315360000}`（`ttl_seconds=0` 在客户端同样归一为 10 年 315360000，不是派生模式）；Issue 响应 `{host_id, host_ref, uid, key_id, version, expires_at, credential}`，`credential` 是 `<36位host_id>.<VBase四段>`，校验归属后落安全存储。重复 Issue 不换 key_id/version/secret，只续期。
   - 本地 `exp` 过期、平台 Reset 或 NATS 鉴权明确失败时，生命周期层必须执行一次 `forceIssue` 并持久化新 composite 后重启，不能无限重连旧 token。
   - 设备 Key 不随登出级联吊销，也不会在每次登录/启动时自动重签；Ensure/Issue 401 或网络错误只进入退避重试与状态日志，**不清用户登录态、不触发登出**。
3. 创建并持有隐藏 WebView，加载本地 `mobile-host.html`，页面就绪后调 `window.aicMobileHost.start(<configJSON 的 JSON 字符串字面量>)`。
4. 原生定时器（前台每 15s）调 `window.aicMobileHost.tick()`，防隐藏 WebView 定时器节流；回前台立即 `tick()` 一次。JS 内部也有 15s interval 兜底，`tick` 幂等（距上次 presence <15s 不重复发）。

### start(config) 字段

```json
{
  "serverOrigin": "https://ivec-ai.com",
  "credential": "<36位host_id>.<4段credential>",
  "deviceType": "ios | harmonyos",
  "deviceName": "展示名",
  "hostname": "hostname/设备名",
  "version": "v0.1.0",
  "numCpu": 8,
  "arch": "arm64"
}
```

### WebView ↔ 原生消息通道

JS → 原生：
- iOS：`window.webkit.messageHandlers.aicMobileHost.postMessage(obj)`；原生回包 `webView.evaluateJavaScript("window.__aicMobileHostReceive(<json 对象字面量>)")`。
- HarmonyOS：ArkWeb `.javaScriptProxy` 注册名 `aicMobileHostBridge`，方法列表 `["post"]`，`post(JSON.stringify(obj))`；原生回包 `controller.runJavaScript("window.__aicMobileHostReceive(<json>)")`。

统一 envelope：

```json
{"type": "invoke", "id": "c_1", "method": "battery", "params": {}}
{"type": "reply", "id": "c_1", "ok": true, "result": {}}
{"type": "reply", "id": "c_1", "ok": false, "error": {"code": "permission_denied", "message": "..."}}
{"type": "status", "status": {"state": "online", "host_id": "...", "online": true, "exec_lang": "js"}}
{"type": "stop"}
```

`window.aicMobileHost` 原生可调用接口：
- `start(configJSON: string): string`（立即返回 `"ok"`，后台异步启动；重复 start 先停旧实例并重建桥对象）
- `stop(): string`（断开 NATS、中止在途脚本、停 JS 定时器）
- `tick(): string`（检查 presence/对时/断线重连）
- `statusJSON(): string`

运行期连接失败统一由 JS Host 进入指数退避并发出 `error/retrying`；`error` 中的
`credential_invalid=true` 表示鉴权失败，iOS/鸿蒙原生据此接管一次强制 Issue。forceIssue 在同一次
恢复中保持到成功，网络失败不会把它清掉；鸿蒙不会立即重启形成热循环。普通网络错误仍由 JS
自己重连，原生不叠加第二套重试循环。

## 三、原生方法清单（`invoke.method`）

全部参数/结果均为纯 JSON。错误给稳定 `code`：`invalid_argument` / `not_found` / `permission_denied` / `unsupported` / `unavailable` / `internal`（附可读 `message`）。原生绝对路径绝不回传给 JS。

### 1. 设备、电池与对时

- `device_info` `{}` → `{os: "ios"|"harmonyos", os_version, model, name, app_version, locale}`
- `battery` `{}` → `{level: number, charging: boolean, state: "unplugged"|"charging"|"full"|"unknown"}`（`level` 0..1，拿不到填 `-1`）
- `server_time` `{}` → `{server_ms: number}`（原生无 Cookie 请求 `GET <serverOrigin>/api/time` 取 `now`；失败不阻断连接，JS 回退系统时间/旧偏移）
- `nearby_relay` / `nearby_attached`：attached 当前未开放；原生字段仅保留内部桥形状，平台不据此刷新附属在线，也不接受 `nearby_configure(mode:"attached")`。direct Nearby 契约见 `nearby.md`。

### 2. 日程（参数 camelCase，时间戳 Unix 毫秒）

- `calendar_calendars` `{}` → `{calendars: [{id, title, color?, read_only?, source?}]}`
- `calendar_events` `{startMs, endMs, calendarId?, limit?}` → `{events: [{id, calendarId, title, startMs, endMs, allDay, location?, notes?}]}`（按 `startMs` 升序，`limit` 默认 100、上限 500）
- `calendar_create` `{calendarId?, title, startMs, endMs, allDay?, location?, notes?}` → `{id}`（缺省 `calendarId` 用默认日历）
- `calendar_update` `{id, calendarId?, title?, startMs?, endMs?, allDay?, location?, notes?}` → `{ok: true}`（未传字段不改；显式传空串 `location`/`notes` 清空）
- `calendar_delete` `{id}` → `{ok: true}`

日历权限由原生检查/请求；`notDetermined` 时可请求系统授权，拒绝/受限返回 `permission_denied`，**不静默返回空列表冒充无日程**。iOS Info.plist 声明 `NSCalendarsUsageDescription` 与 `NSCalendarsFullAccessUsageDescription`；鸿蒙 `module.json5` 声明 `READ_CALENDAR`/`WRITE_CALENDAR` 及 reason 文案。

### 3. 受管文件原语（逻辑路径，根 `/`）

原生把逻辑绝对路径映射到 App 专属持久目录（iOS `Documents/aic-mobile-fs`，鸿蒙 `context.filesDir + '/aic-mobile-fs'`）。拒绝 NUL、`..` 越根与符号链接逃逸（解析后仍在根内）；返回不含原生绝对路径。

- `fs_stat` `{path}` → `{kind: "file"|"directory"|"none", size?, mtimeMs?}`（不存在回 `kind:"none"` 不报错）
- `fs_read` `{path, offset?, length?}` → `{dataBase64, size, mtimeMs}`（`offset` 字节偏移默认 0，`length` 默认且最大 256KiB；返回文件总大小 `size`）
- `fs_write` `{path, dataBase64, append?}` → `{size, mtimeMs}`（`append` 非 true 时临时文件/rename 原子替换并自动建父目录；`append:true` 追加）
- `fs_list` `{path}` → `{entries: [{name, kind: "file"|"directory"|"symlink", size?, mtimeMs?}]}`（单层、按 name 升序）
- `fs_mkdir` `{path}` → `{ok: true}`（递归创建）
- `fs_remove` `{path, recursive?}` → `{ok: true}`
- `fs_move` `{src, dst}` → `{ok: true}`

JS 侧 `src/fs-text.js` 在这 7 个原语上实现 `fs` 工具 `Method="text"` 的 `read/write/edit/ls/rg` 五动作（`read` 1 基行号 `N\t`、128KB 上限与 `total_lines/range`；`write`/`edit` 返回 `{ok, ...}` JSON 文本且 `edit` 部分成功保留并写回；`ls` `{cwd,dir,items,truncated}`；`rg` `{files:[...]}` 支持列举与内容搜索/glob/smart-case/context/limit）。常见图片返回 `attrs.image_data` data URI。`fs` 错误以 `Response.error` Fault 返回（`effect:"none"`）。

## 四、注入 QuickJS 沙箱的全局面

脚本为 async 函数体，支持顶层 `return`；返回字符串直接作 `content`，其它值 `JSON.stringify`（`undefined` 输出空串）。结果上限 64 KiB（截断标 `attrs.truncated="true"`）。

- 常量：`AIC_USERID`、`AIC_SESSIONID`、`AIC_STDIN`
- `commands()` → `[{name, desc}]`（设备函数发现面）
- `phone.info()`、`phone.battery()`、`phone.calendars()`（返回数组）、`phone.calendarEvents(params)`（返回数组）、`phone.calendarCreate(params)`、`phone.calendarUpdate(params)`、`phone.calendarDelete(params)` — 原生桥错误抛 `Error(message)` 并带 `e.code`。
- 文件管理由 AI `fs` 工具完成，不在 `phone` 下重复暴露。

## 五、线上分发、结果与取消细节

- Host 订阅 `u.{uid}.h.host_{hostID}.>`（唯一订阅，契合 host JWT `Sub.Allow`）；收到 `*.tools.req` 后按 `protocol.Decode` 等价严格字段校验 → 校准平台时钟 `NatsVerify`（canonical JSON 字段序 + Go `EscapeHTML` 转义对齐）→ `caller == uid` → nonce 去重 → `dispatch`。回复用 `msg.respond`（nats.js 发布到 `msg.reply`，契合 ResponsePermission，无需额外 inbox 订阅权限）。
- `caller.Scope == "fs"` 只允许 `fs` action；`action == "cancel"` 按 `CancelByRequest` 语义严格匹配 `cancel_id` + `uid` + 会话 `origin`。
- 结果回 `protocol.Response`（`protocol:"hosts_nats/3"`、`request_id`、`result` 或 `error`）。
  - 脚本正常/业务抛错回 `Output`：`exit_code:"0"` / `"1"`（`stderr` 携带 console 预览）。
  - 执行超预算（`min(exec.wait_ms, 信封剩余 deadline)`）被中断时回 `Output` `exit_code:"124"`（普通工具结果，提示副作用可能已发生）。
  - 被 `cancel` 中止回 `cancelled` Fault。
- 纯同步 CPU 死循环由 `Date.now()` 超时中断兜底；异步脚本在下一次 yield 立即响应 cancel。VM 销毁前先给挂起 deferred 回错并限时无中断跑完收尾 job，防止残留栈引用触发 `JS_FreeRuntime` 断言。
