# 设备执行、文件与工具服务

MCP 服务经统一 commands 机制与 exec/vtools 适配后注册为 vsh 根命令，工具调用直达（`<alias> <tool> [flags]`）；设备不再提供 `mcp` 根命令。平台 exec/fs 直接调用执行器和文件服务，UI/page/cloud 不实现 MCP。命令连接技能包安装的服务（官方 browser/CUA/blender 也是普通技能包）和 owner 在 `commands` 配置段定义的独立服务，没有平台 MCP server 或 exec、fs.* 的 MCP 注册。共享连接使用官方 Go SDK v1.7.0。

本文只描述现行契约：入口与路由、配置与运行、结果与边界，以及 vsh 与 MCP 的执行分工。命令准入与资源规则细节见 [host-sandbox.md](host-sandbox.md)，MCP 参数映射见 [host-vtools.md](host-vtools.md)。

## 协议版本、信封标签与升级发现（全端唯一契约）

先把三个容易混淆的线上字符串分清楚——它们的用途和取值不同，**不要混为一个字段**：

| 名称 | 常量与当前线上值 | 用途 |
| --- | --- | --- |
| **接入协议版本标签**（服务端最低要求） | Go `protocol.ConnectProtocolVersion = "aic/1"`；JS `CONNECT_PROTOCOL_VERSION = "aic/1"`；C `AIC_CONNECT_PROTOCOL_VERSION`（`aic_nats_wire.h`，当前 `"aic/1"`） | 客户端在 NATS `CONNECT` 的 `name` 中声明自己的版本，服务端按数值门禁 `client >= min` 做准入；抬最低版本时改更高完整标签（如同族内 `"aic/1.2"`） |
| **NATS / HTTP 工具信封协议标签**（主版本族） | Go `var protocol.ToolProtocol`（由 `ConnectProtocolVersion` 派生主版本族，当前 `"aic/1"`）；JS `TOOL_PROTOCOL`；C `AIC_PROTOCOL_NAME` | NATS `tools.req` 与 HTTP `/api/hosts/{id}/proxy` 的 `Request.protocol` / `Response.protocol`、`caps.tool_protocols` 元素、`caps.mgmt.transports.proxy.protocol`，以及 NATS 签名 HMAC 域前缀 |
| **WebRTC 工具通道协议标签**（host ↔ host） | Go `protocol.RtcToolProtocol = "aic_rtc/1"` 与 `protocol.RtcChannel = "aic_rtc/1"`；JS `RTC_TOOL_PROTOCOL` | WebRTC 工具 DataChannel 标签（`RtcChannel`）与 `aic_rtc/1` 帧内 `Request.protocol` / `Response.protocol`、`caps.mgmt.transports.rtc.protocol` |
| **近场配置协议名** | `NearbyProtocol = "aic_nearby/1"`（`core/protocol/nearby.go`） | 本地 BLE `hello`/`apply`/`relay` **外层**帧的 `protocol`（平台不感知，见 [nearby.md](nearby.md)） |

### 1. 版本标签语法与数值比较

- 完整协议版本标签格式：`"aic/" + 点分非空纯数字段`（如 `"aic/1"`、`"aic/1.1"`、`"aic/1.10"`）。前缀必须是小写 `"aic/"`，每个数字段只能是 ASCII 数字（不允许 `v1`、负号、空段 `1..2`、尾点 `1.` 或首尾空格；数值上限按 63 位无符号正整数范围解析/安全整数校验）。
- **比较入参一律是完整标签**：`CompareProtocolVersion(a, b)` / `ProtocolVersionAtLeast(client, min)`（JS `compareProtocolVersion` / `protocolVersionAtLeast`，C `aic_protocol_version_at_least`）都要求带 `"aic/"` 前缀，比较时剥前缀后逐段做**整数数值比较**，缺省尾段按 `0` 补齐——`aic/1 < aic/1.1`、`aic/1.10 > aic/1.2`、`aic/1 == aic/1.0`。裸数字 `"1"` 或 `"1.1"` 作为标签入参返回 false / error（JS 返回 `NaN`）。
- 标签合法性检查：`IsProtocolVersionLabel(label)`（JS `isProtocolVersionLabel`、C `aic_protocol_version_label_valid`）。**客户端必须先确认服务端返回的 min 标签格式合法，再判 `<` 是否成立**：非法的 `min_protocol_version`（例如服务端配置错误返回裸数字）只按普通探测失败处理，绝不把“格式坏值”误判成“客户端过旧”而锁进升级状态。

### 2. CONNECT 握手声明与平台门禁

- **线上 CONNECT `name` 格式**：`"<ConnectProtocolVersion>/<instance>"`（当前即 `"aic/1/<instance>"`）。格式要求：以 `aic/` 开头、第二段是合法点分数字段、实例段非空且不含空白字符（实例内部允许再含 `/` 路径段），整体首尾无空白。`ConnectClientName(instance)`（JS `connectClientName`、C `aic_nats_format_connect_name`）负责拼装。
- `ParseConnectProtocolVersion(clientName)`（JS 同名函数）校验上述格式，返回**完整版本标签 `"aic/" + 数字段`**（例如 `"aic/1"` 或 `"aic/1.1"`）。
- 平台门禁在 `natsauth.authorizeDeviceKey` **查库和解析 token 之前**执行：`ParseConnectProtocolVersion` + `ProtocolVersionAtLeast(pv, ConnectProtocolVersion)`。因此当服务端 `ConnectProtocolVersion = "aic/1"` 时：低于 `aic/1` 的客户端被拒，`aic/1`、`aic/1.1` 等 `>=` 者放行。
- 拒连时平台回 `ProtocolVersionUpgradeError(min, client)` 构造的错误（文本形如 `protocol_upgrade_required: server requires protocol >= aic/1.1, client is aic/1; please upgrade client`，固定标识常量 `ConnectProtocolUpgradeCode = "protocol_upgrade_required"`）。
- `caps.client_version`（软件版本如 `"v0.14.0"` 或任意自定义字符串）**只做展示入库**，绝不参与门禁；旧 `MinPodVersion` 门禁已删除，`agent_version` 字段已废止。

### 3. 为什么工具信封用 `ToolProtocol` 族标签而不随小版本漂移（核心设计）

门禁允许“高于最低版本的新客户端”连进来（例如 `min = aic/1.1` 时 `aic/1.2` 也能连）。如果信封 `Request.protocol` 或 HMAC 前缀用精确版本 `aic/1.2`，而服务端只接受自己的 `aic/1.1`，那么合法的新客户端反而会被信封精确相等校验拒掉。

所以本契约采用**门禁比完整版本、信封认主版本族**的两层规则：

- `ToolProtocol` = `"aic/" + major(ConnectProtocolVersion)`（如 `ConnectProtocolVersion` 为 `"aic/1"` 或 `"aic/1.1"` 时，`ToolProtocol` 都是 **`"aic/1"`**）。
- 只有主版本跨大族（例如升到 `"aic/2"`）时，`ToolProtocol` 才变为 `"aic/2"`——跨主版本信封格式不相容，需全端同步升级；同主版本族内（`1`、`1.1`、`1.2`…）信封格式与签名规则兼容。

`ToolProtocol` 具体落点：

1. **内层 `Request.protocol` 与 `Response.protocol` 按传输区分**：NATS `tools.req` 与 HTTP `/api/hosts/{id}/proxy` 用 `ToolProtocol`（`"aic/1"`）；WebRTC host ↔ host 工具帧（DataChannel `aic_rtc/1`）用 `RtcToolProtocol`（`"aic_rtc/1"`）。外层 NATS `NatsRequest` 本身没有顶层 `protocol` 字段，协议值在内层 `request.protocol`（响应在顶层 `response.protocol`）。
2. **NATS 签名与验签（分静态 Key 与 Cookie/Web 两类）**：HMAC-SHA256 输入为 `[]byte(ToolProtocol + "\n")`（当前 `"aic/1\n"`）拼接 `json.Marshal(NatsRequest{Signature:""})` 的 JSON 字节。静态 Key host（DB `device_key_id` 非空）走 `NatsSign`/`NatsVerify`（校验目的身份、时效窗、HMAC 签名、`request.protocol == ToolProtocol` 与 `Request.Validate()`，信封验签绑定精确 subject `u.{uid}.hdn.{host_id}.tools.req`）；Cookie/`u2.` 票据常驻 host 与 `web_` host 无 `DeviceKeyID`，由平台免 HMAC 发送，走 `NatsVerifyUnsigned`（**拒绝非空 `signature`** 与中继 `relay_host_id`，其余目标/窗口/协议校验与签名版一致）。Web host（`web_host_agent.js`）按同一规则校验。RTC `RtcRequest.Validate` 校验 `Tool.Protocol == RtcToolProtocol`。
3. **caps 传输声明**：`caps.tool_protocols = [ToolProtocol]`（当前 `["aic/1"]`）；`caps.mgmt.transports` map 中 `"proxy"` 对应 `{enabled:true, protocol:ToolProtocol, commands:["fs"]}`，开启 RTC 时 `"rtc"` 对应 `{enabled:true, protocol:RtcToolProtocol, commands:["fs","exec"]}`（即 `"aic_rtc/1"`）。
4. **NATS 订阅拓扑与权限收敛（无 `host_` 前缀、无 `cred_ver`、无 inbox 通配）**：
   - 上行 caps / presence：`u.{uid}.hup.{host_id}.caps` 与 `u.{uid}.hup.{host_id}.presence`（`CapsSubject` / `PresenceSubject`）。
   - 下行工具请求：`u.{uid}.hdn.{host_id}.tools.req`（`HostToolReqSubject`），客户端精确订阅且带 queue group `host_id`（`nc.QueueSubscribe(subj, hostID, ...)`），不再订阅 `h.{host}.*` 或 `HostInboxSubject` 通配。
   - WebRTC 信令：**对称收发都走收件方 `u.{uid}.hdn.{peer_host_id}.rtc.in`**（`HostRTCInSubject`）。所有 Go host 额外精确订阅自己的 `rtc.in`；发信令时在 `RtcSignal` 中填 `from`（本机 host_id）与 `to`（对端 host_id），接收端 `HandleSignal` 拒绝 `from` 为空、`to` 非本机或 `pc` 非法的信令。
   - 客户端 JWT 权限模板统一（静态 Key 与 `u2.` 票据共用）：`Sub.Allow` = 自己的精确 `tools.req` + 精确 `rtc.in` + `u.{uid}.s.>` + `u.{uid}.aigc.>`；`Pub.Allow` = `u.{uid}.hdn.*.rtc.in` + 自己的精确 `hup` caps/presence（**不含 `tools.req`**）；`Subs = 64`。`tools.req` 只有平台 bootstrap 内部连接可发布。
5. **凭据与身份双模式（`exec/host`）**：`Client` 支持静态 Key（`Option.Key` / `K_tool` 派生，`allowUnsigned=false` 强制 HMAC）与 Cookie 会话票据模式（`Session *SessionAuth{NatsToken, Bearer}`，`SetSessionAuthProvider` / `HasSessionAuthProvider` 支持无静态 Key 启动，`allowUnsigned=true` 走 `NatsVerifyUnsigned`）。Cookie 票据模式下客户端仍发 `hup` caps/presence、仍按平台规则维持在线（心跳路径不逐拍查 DB Key）。

### 4. 公开版本发现端点与 broker 拒因抹平问题

- **公开免登录端点**：`GET <平台地址>/api/link/protocol`（`api/link/init.go` 注册 `vigo.SkipBefore` + `ProtocolInfo`）。响应带 `Cache-Control: no-store`，JSON 为 `{"min_protocol_version":"aic/1","rtc_ticket_pubkey":"<base64url 编码的 32 字节平台 Ed25519 公钥>"}`。`min_protocol_version` 是完整版本标签；`rtc_ticket_pubkey` 供 Go host（`fetchRTCTicketPublicKey`）与 Web（`ui/assets/libs/rtc_ticket.js` 与 `web_host_rtc_server.js` WebCrypto importKey）本地离线验 `RtcTicket` 签名。
- **为什么不能只靠 NATS 拒连错误文案**：实测 NATS broker 会把 auth callout 返回给客户端的自定义错误统一抹成 `nats: Authorization Violation`。因此客户端虽然从服务端收到了带 `protocol_upgrade_required` 的 auth response 逻辑，在普通客户端 `CONNECT` 报错文本里看到的仍只是笼统 `Authorization Violation`。所以客户端在鉴权类失败时回查这个公开端点拿到 `min_protocol_version`，本地比较 `ConnectProtocolVersion` 是否满足 `>=` 才可靠。
- **兼容降级探测行为**：若旧服务端没有 `/api/link/protocol`（HTTP 非 200 / 超时 / 返回非法标签格式），探测视为失败并回落到原有普通凭证失败重试逻辑，不会误判升级。

### 5. 三端客户端确认协议过旧后的真实处理行为

| 客户端 | 进入判定条件 | 确认过旧后的状态与重试行为 | 解除条件 |
| --- | --- | --- | --- |
| **Go Pod**（`exec/host/client.go` `handleAuthRejection` + `protocol_version.go`） | NATS auth error（或错误含 `protocol_upgrade_required`）进入处理：先查 `/api/link/protocol`（4s 超时、4KiB 限长、校验合法标签）。本地不满足 `>= min` 或错误文本直接含升级 marker 即确认 | `markProtocolUpgradeRequired`：打 FATAL 日志，`state.json` 写入 `last_error`（如 `客户端协议版本过旧，请升级客户端（服务端要求协议 >= aic/1.2，当前客户端协议为 aic/1）`）；在 `lifecycleMu` 内置内存标记 `protocolBlocked=true` 并停 RTC、关连接。后续 `connect()` 见 `protocolBlocked` 直接拒绝重连（自动连接循环也停止排程） | `protocolBlocked` 是内存标记，**重启进程/客户端**后清零重新尝试（升级二进制后即可连；旧二进制重启后下次鉴权失败会再次探测锁回）。若探测接口失败且错误无 marker，回落原凭证 strikes 计数重试 |
| **移动端 JS Host**（`mobile/host-runtime/src/host-client.js`） | `ensureConnected()` 失败时：错误含升级 marker，或属于凭证类错误（`isCredentialFailure`）时查 `GET <serverOrigin>/api/link/protocol`（`fetch` `cache:"no-store"`，5s AbortController 超时，`isProtocolVersionLabel` 校验返回值）且本地 `CONNECT_PROTOCOL_VERSION < min` | 置 `upgradeRequired = true`，清 `connectTimer`，发 status：`state:"error"`、`upgrade_required:true`、`last_error:"客户端协议版本过旧，请升级客户端（…）"`（该中文文案不含凭证错误关键词，故 `credential_invalid=false`）。`ensureConnected`、`tick()` 与连接关闭回调全部检查 `upgradeRequired` 并停止自动重连；`status()` / `statusJSON()` 均透出 `upgrade_required` | 重新调用 `window.aicMobileHost.start(config)`（内部 `stop()` 后重置 `upgradeRequired=false`）或重启 App 重新 `start` |
| **ESP32 固件**（`esp/components/aic_client/src/aic_client.c`） | NATS 层 `EV_NATS_ERR` 时：若 `last_err` 含 `AIC_PROTOCOL_UPGRADE_MARKER`（`"protocol_upgrade_required"`）或 `check_protocol_upgrade_required` 查询成功（HTTP GET `/api/link/protocol` 4s 超时、body 上限 511B、JSON arena 4KiB、`min_protocol_version` 长度 `<32`、`aic_protocol_version_label_valid` 且本地不满足 `>=`） | 设置固件状态 `AIC_CLIENT_UPGRADE_REQUIRED`（消息 `"protocol too old; please upgrade client firmware"`，日志打印服务端要求版本与本机版本完整标签），随后 **`reconnect_sleep(h, 60000)`（60s）后 `continue` 循环**——即 **60 秒低频退避重探**，与 Go/JS 停止重连不同（防热循环但保留低频探测） | 刷入新固件重启后自然重新连接；若服务端门槛仍未满足，下一次失败仍进 60s 退避。普通非协议鉴权失败走 `consecutive_auth_fails`（≥3 次进 `CREDENTIAL_INVALID` 降频） |

**移动端原生壳 UI 现状（如实边界）**：JS Host 确认过旧时已通过隐藏页原生消息通道发送 `type:"status"` 包（`status` 里带 `upgrade_required:true` 和 `last_error`），但原生壳当前处理是——iOS `MobileHostRuntime.swift` 仅保存 `lastStatus` 并打状态日志；鸿蒙 `MobileHostController.ets` 保存 `lastStatusJSON`、调用 `onStatusChange` 回调且**只在 `credential_invalid === true` 时触发凭证恢复**（升级状态不会误触强制重签设备 Key）。**两端原生界面目前尚未针对 `upgrade_required` 弹专门的升级弹窗/页面**；数据面已经就绪，原生提示展示接线已列入 `../development/todo.md`。

### 6. 破坏性升级影响面与上线顺序

- `ToolProtocol` 主版本族机制保持 `"aic/1"` 不变（`ConnectProtocolVersion` 未 bump），但 **NATS subject 结构（`h.`/`cred_ver`/`host_` 前缀 → `hup`/`hdn`）、JWT 权限模板（`Subs=64`、无 `tools.req` 发布权）、WebRTC DataChannel 标签与协议（`aic-tools`/`aic/1` → `aic_rtc/1`/`aic_rtc/1`）、信令路由（对称 `rtc.in` + `from`/`to`）和 RTC 票据算法（HMAC 派生 `RtcDirectKey` → 平台 Ed25519）均做了不兼容变更，没有保留任何兼容层**。旧版 Pod、旧版手机 App、旧 ESP32 固件与旧缓存网页连上新后端都会因 subject 不匹配或 JWT 权限拒绝而失败。
- **上线顺序**：① 先发新版 `aic-pod` 客户端 / 移动端包 / ESP32 固件；② 部署 `aic` 后端与新版前端资源；③ **刷新并抽样验证 ESA/CDN 边缘缓存与浏览器强刷**（所有客户端必须同批换新）。

## 入口与路由

- AI 设置 `exec._host=设备ID`，完整脚本经签名 NATS 到设备。脚本中的服务命令只解析本机服务别名，无跨设备目标参数。
- UI 用 `$hosts.openTools(hostId)` 建立 RTC 连接，通过 `execCall(script, {stdin})` 调同一套 vsh 命令；JSON 参数经 stdin 传递，结果读取命令 stdout。
- 文件 HTTP proxy 只转发原生 fs 请求，设备再次限制 scope=fs。

NATS 使用 `NatsRequest`（JSON 字段 `host_id`、`relay_host_id?`、`subject`、`caller`、`origin?`、`agent_id?`、`scope?`、`authorization_until_ms`、`grant_approved?`、`nonce`、`deadline_ms`、`request`、`signature`）。内层 `request` 即工具 `Request{protocol, request_id, action, exec?|fs?|cancel_id?, timeout_ms?}`，`action` 只有 `exec`/`fs`/`cancel` 三种（**界面命令不新增 kind、不加字段**，原生 host 的界面能力走 `ui` 根命令）。`request.protocol` 为 `ToolProtocol`（`"aic/1"`）；静态 Key host 的 `signature` 为 HMAC-SHA256（`ToolProtocol + "\n"` + 置空 `signature` 后的 Go JSON 字节），Cookie/web host 免 HMAC（`signature` 空）。响应 `Response` 含 `protocol`、`request_id`、`result` 或 `error`。

RTC 工具调用使用可靠有序的 DataChannel（标签 `RtcChannel = "aic_rtc/1"`），帧内层 `protocol` 为 `RtcToolProtocol`（`"aic_rtc/1"`）。票据改由平台 Ed25519 私钥签名（域 `aic/host/direct-ticket/v2`，结构含 `caller_host_id?`、`session_id?`、`agent_id?`），接收方用 `/api/link/protocol` 的 `rtc_ticket_pubkey` 离线验签；票据准入 TTL 1m，租约 5m，支持 `renew` 续租。`exec/rtc` 新增主动外呼 `Service.OpenTools(ctx, DialOptions{TargetHostID, PCID, SessionID, GetTicket})` 与可复用 `ToolConn`（`Request`/`Renew`/`Close`），`exec/host` 通过 `Client.CallHost(ctx, targetHostID, req)` 提供统一调用入口：目标为空或等于自身 `host_id` 时本地直调 `HandleTool`（不走网络），否则复用/建立 `aic_rtc/1` 连接远端调用。每帧只允许以下一种载荷（`RtcRequest`）：

- 身份验证：`{id,auth:"open"|"renew",ticket}`，票据绑定被叫 host_id、发起方（可含 `caller_host_id`）与 DTLS 指纹。
- 原生操作：`{tool:{protocol,request_id,action,exec?|fs?|cancel_id?,timeout_ms?}}`。**RTC 帧不携带也不接受 `grant_approved`**，RTC 调用方 `GrantApproved` 恒为 `false`（`grant`/`no_sandbox`/`nosandbox` 提权一律拒绝）；审批事实只能来自平台签名/平台专属发布的 NATS 信封。

取消按 request_id 找到同用户、同会话的执行。MCP 命令复用执行上下文，由 Pod SDK 将取消传给服务；没有独立的 RTC MCP 分支或取消协议。

## 配置与运行

```yaml
commands:
  local:
    run: [/absolute/path/custom-server]
    protocol: mcp
    cwd: /absolute/workdir
    idle_timeout: 30m  # 可选：空闲有效期，缺省空 = 随 Pod 常驻
  remote:
    url: https://service.example/mcp
    protocol: mcp
```

pod 不内置任何服务逻辑：browser/CUA/blender 都是 aic-skills 的普通设备包，包根 `manifest.json` 通过 `host` 声明命令及其内嵌 `streams`（如 `run: [bin/browser]`、`protocol: mcp`、`idle_timeout: 30m`）。browser/cua 启动定版预装，预编译 `bin/<name>` 只随 Desktop 发行包内嵌（纯 CLI 不带设备程序）；blender 与第三方包经 `commands install <id>` 安装，设备侧按包内手册准备运行程序。Desktop 分发运行依赖与预编译设备程序；纯 CLI 按技能说明安装上游软件。每条命令的 run 与 url 二选一；cwd 必须绝对路径，进程可设 no_sandbox:true。远程 MCP URL 只接受 `http/https`，不接受 `tcp://` 或其他 scheme。owner 也可用 `commands add/remove [--persist]` 在会话里增删（需 exec 规则放行 `commands`；不带 --persist 进程级生效）；删除配置即停用服务，不再保留 disabled 标记。当前远程 HTTP 使用设备网络规则、不继承 shell env、不跟随重定向；没有 OAuth/token 管理器。

stdio 服务懒启动并复用一个 SDK session。进程由 vbox 负责；manager 只拥有配置与连接。一次取消不关闭服务；退出后的下一次显式调用可重新建连，失败写操作不自动重放。服务或启动权限配置更新时关闭旧连接。

`idle_timeout` 是每个服务条目的空闲有效期：服务启动或最后一次使用（取连接或在途请求结束）后经过该时长无任何调用即被回收，下次调用重新懒启动；在途请求算活跃，调用即续期，缺省空值表示随 Pod 常驻。回收是控制行为，不写故障日志（记一条生命周期日志）。回收只关闭该条目的连接与受管进程；技能包服务（browser/CUA/blender）的生命周期由 command hub 与各包自管，Pod 不代管上游 daemon。

所有统一注册服务的调用门都是别名本身（`grant cmd <alias>` 放行该服务全部工具与流）。技能包服务默认受沙箱约束，免沙箱只能由设备 owner 用 `commands config <alias> --no-sandbox` 授予（包内 manifest 不许声明沙箱姿态）；官方 browser/CUA 通常需要免沙箱，以访问 Chrome 私有状态和系统桌面。进程 cwd/env/沙箱固定；按调用 session 获得的临时文件权限不扩展常驻进程沙箱。服务授权是设备能力授权，原生 fs 规则不会隔离浏览器或桌面操作。browser 默认用上游 `--filesystem-root` 限制显式文件参数为 Pod 工作目录；其余业务权限由上游服务负责。原生 exec 的 nosandbox 需可信审批；第三方 MCP 的 no_sandbox 只能由设备所有者在配置中设置。

exec 只接受完整 vsh 脚本；命令面 = vsh 默认 registry（`sed`/`grep`/`cut`/`sort` 等内建）+ 四个核心扩展命令（contrib 的 `jq`、`awk`、`html-to-markdown` 与 `vhtml/toolkit` 提供的 `vhtml` 模板检查，内嵌 goja 运行编译核、无需 Node）+ 本端平台命令（`commands`/`ssh`/`scp`/`sftp`/`grant`/`bg`/`pull`/`push`/`open`）+ 已登记的服务根命令（技能包安装的服务与 `commands add` 添加的服务；`<alias>` 无参列工具目录，`<alias> <tool> --help` 看参数表）。cloud（aic）与设备共用同一核心命令集（同一 `execution.NewRegistry()`）；`commands` 指令只展示平台自定义指令与已登记服务，常见命令不重复列出。（2026-10-12：`skill` 命令在设备端退役——包/文件拉取改用 `pull`，走 /fs/cloud HTTP 面。）

设备端每次 exec 注入平台会话身份：`AIC_USERID`（平台用户 id）、`AIC_SESSIONID`（会话 id）与 `AIC_AGENTID`（Agent id，无则空串），与 cloud 端同名同义。取值来自已认证信封（`Caller.Subject` / `Caller.Origin` / `Caller.AgentID` ← `NatsRequest.agent_id` 或 RTC 票据租约 `AgentID`，非空时须满足 `ValidID` 并随签名 preimage 保护），不经脚本参数。`ui` 根命令经 `UICommandRequest{UserID, SessionID, AgentID}` 把同一组身份传给工作区 UI 桥（对应页面内层 `ui` 脚本的 `AIC_USERID` / `AIC_SESSIONID` / `AIC_AGENTID` 与 `ctx.userId/sessionId/agentId`）。脚本可以修改自己的 env，但平台不信任脚本 env，执行归属始终取自认证信封。`AIC_` 前缀避开设备本机同名变量；本机若已有同名变量，以平台值为准。

## 结果与边界

原生 RTC 请求与 NATS 消息上限 1 MiB。RTC 工具响应不超过 16 KiB 时为 JSON 文本，更大的响应使用 4 字节大端总长度头和连续的 16 KiB 二进制片段，完整 JSON 上限 16 MiB；并发响应按整包串行发送，认证文本不参与二进制重组。前端有界重组并校验 UTF-8，未完成响应超时或连接关闭时释放缓存；发送失败关闭连接，使待处理请求立即失败。此能力需前端与 Pod 同步升级。

服务命令复用现有 exec 结果规则：AI 路径可返回预览与日志引用，RTC 直连返回完整结果。vsh 的 `ResultAttrs` 将命令元数据随 `ExecutionResult.Attrs` 传到 `protocol.Output.Attrs`，host 自己的 exit_code/stderr/truncated 等系统键优先。引擎的 stdout/stderr 内存采集上限仍分别为 8 MiB、1 MiB；仅 RTC 前台执行完成后，对截断的流从本次执行自有日志中有界补全，最终响应仍受 16 MiB JSON 总上限约束。补全不重新执行命令；日志读取失败或结果超限明确返回错误并保留可用日志元数据，不返回半截成功结果。NATS 预览与日志引用规则保持不变。

服务根命令 `<alias> <tool> --image-preview WIDTHxHEIGHT` 显式启用设备端图片预览，每边必须为 1..4096。成功结果中的 image 内容等比缩入指定尺寸、小图不放大，JPEG 质量从 70 起按需降低，单图不超过 600 KiB；上游 structuredContent、capture_id、annotations 与其他元数据保留，图片 `_meta["aic.dev/image-preview"]` 增加 `source_width/source_height/width/height`，供调用方还原上游截图坐标。CUA UI 使用 `1280x720`。工具错误结果不做预览转换，压缩失败不重跑工具。

所有 MCP Provider 的 ImageContent 在命令输出前统一脱离 stdout：单图字节进入 attrs `image_data`，多图进入 JSON 数组 `image_datas`；content 保留位置、mime 与其他元数据，`data` 清空，`_meta["aic.dev/image-data"]` 标记对应 attr/index。AI 由平台现有图片通道落盘为视觉附件；RTC 的通用 execCall 按标记回填标准 MCP ImageContent。转换同时适用于工具错误结果，不识别 browser/CUA 等服务名，不需要截图文件或文件授权；无效图片、压缩失败或图片总量超限明确报错。

大文件走 fs source/upload 分块。工具失败使用 isError 并退出非零，可保留部分结果。除显式图片预览与统一图片字节脱离外，工具名称、schema、content、structuredContent、isError 与 _meta 使用上游值。执行取消使用 cancel(request_id) 或 bg kill，MCP 协议细节由 Pod SDK 处理。

`commands` 管理面提供 list/info/add/remove/config/start/stop/restart；不引入调试直通、prompts、sampling、任务引擎或技能依赖求解器。服务的业务权限仍由对应服务负责，MCP 传输本身不是沙箱。

browser 与 cua 各自提供技能包自带 UI（与 AI 共享设备会话/桌面）：browser UI 使用 `browser:view` 实时画面与键鼠交互；CUA UI 使用 `cua_cast:view`（H.264/HEVC 画面）与 `cua_cast:control`（画质/显示器切换与输入控制）流，并保留 `check_permissions({prompt:false})` 只读权限诊断。详见 [../guides/browser.md](../guides/browser.md)。

依赖与用法见 [browser](../../../aic-skills/browser/SKILL.md)、[CUA](../../../aic-skills/cua/SKILL.md) 与 [构建发行](../guides/release.md)。

技能包的流通道由包根 `manifest.json` 的 `host.<alias>.streams` 声明，command hub 落地为 `<alias>:<stream>` 标签的 RTC DataChannel（见 `exec/host/command_registry.go`）；Pod 仅做分片传输，不解析流内容。`rtc.Config.Streams` 只查统一 command hub；通道冲突、非法标签及增删/换型语义见 host-vtools.md §4。同一 peer 上每个标签最多一条流，同标签重连是 replacement（先登记新通道再关旧的，容忍客户端 close+open 竞态）；客户端 openTools 不池化连接，不同观看者各有 peer，互不影响。

## 执行边界（vsh 与 MCP）

以下规则为现行执行边界：

- 外层 `exec._host` 唯一选择执行端；MCP 服务命令不选择目标。
- cloud/设备执行完整 vsh 脚本。内建、CLI、脚本、管道、重定向和 bg 使用现有执行器，原生程序经 vbox 启动。
- 执行方言按 `caps.exec_lang` 分四种：`vsh`（默认，vsh 脚本）、`js`（移动 QuickJS WASM async JS）、`webjs`（浏览器原生 async JS，Web 临时 `web_` host 的界面执行器在浏览器主线程 `host_runtime.js` 中执行，不进 vsh、不在 Pod 启动进程）、`cmd`（嵌入式 ESP32 单命令行分发器，脚本为单条 `命令 [--flags]`，`commands` 查命令、`--help` 查参数，不支持管道或多行脚本）。
- `caps.ui_bridge: true` 表示该 host 支持统一 `tabs`/`ui` 界面控制，`host_list` `caps` 列显示 `ui` token；`caps.fs.actions: []` 明确不支持 `fs`（`nil`/未声明才是全集），`host_list` 不会为它显示 `fs`。桌面 `go_host` 有 `UICommandHandler` 时上报 `ui_bridge: true`；移动 JS Host 上报 `ui_bridge: true` 并在 `exec[js]` 沙箱里提供全局 `tabs`/`ui`；ESP32 为 `exec_lang="cmd"`、无 `fs`、无 UI 桥。
- 原生常驻 host 的界面控制通过 `exec/host/ui_commands.go` 注册的两个根命令：**`tabs [--tab_id N]`**（无参返回全部 tab 及窗口列表 `[{tab_id,title,url,active,windows}]`，指定 `--tab_id` 只返回该 tab 的窗口数组 `[{id,title,url,mode,minimized}]`）与 **`ui`**（在指定 tab 执行 UI JavaScript 脚本，参数仅 `--tab_id N`（默认 0）与 `--script '...'` / `--script -`（stdin）/ `--input '{"tab_id":N,"script":"..."}'`）。`ui` 不设子命令白名单，不把 `open`/`win` 等页面命令映射成 vsh flag；脚本在目标 tab 页面内使用页面自身的命令表执行。未设置 `UICommandHandler` 时明确报错退出码 127，不静默成功。
- exec/fs、技能搜索/读取、云端 HTTP API 都没有 MCP 副本。Cloud 当前没有 MCP 服务配置。
- 统一命令门均为别名本身；共享服务的 cwd/env/沙箱来自设备配置，不随某次 shell 改变。配置更新或 Pod 退出时回收服务，单次取消不关闭整个服务。
- UI 与 AI 都按原生 request_id 取消执行，Pod 内 SDK 将上下文取消传给 MCP 服务。取消不回滚副作用；响应丢失不自动重放。
- `skills` 工具的 search/load 读取云端静态内容，fork 创建副本（均 cloud 端接线）。安装脚本、CLI 或 MCP 程序按说明执行。
- **设备凭证双模式**：① 静态设备 Key（`config.key` = `<host_id>.<vbase 四段 credential>`）：JWT 前三段作 NATS `auth_token` 与 HTTP Bearer，第 4 段 `client_secret` 只在本地派生 `K_tool` 作 NATS HMAC；CLI Pod 与移动端 JS Host、ESP32 走此模式。② 动态 key（原生 `type=access` access JWT，Desktop GUI 登录态）：`EnsureHostOnly` 只取常驻 `host_id` 不写静态 Key，每次连接直接把原生 `vb_access` access JWT 作为 CONNECT `auth_token`（`SessionAuth.NatsToken`，统一走 `/api/link`，无 `connect-ticket`/`u2.` 接口），Auth Callout 用 `vbaseauth.ValidateKey` 校验，工具信封免 HMAC。拉取 `/fs/cloud` 或 `/direct-tickets` 的 Bearer 在会话模式下用 `SessionAuth.Bearer`（`vb_access`）。Go 端细节见 [../architecture/overview.md](../architecture/overview.md) 与 `mobile-host.md`。
- **pull/push**（设备端平台命令）：设备 ↔ 平台云盘走 `/fs/cloud` HTTP 面——`pull <云端路径> [本地路径]` 支持文件与目录递归拉取，`push <本地路径> <云端路径>` 当前仅推单文件（目录 v1 拒绝，测试 `TestPushFileAndDirRejected` 锁定）；HTTP Bearer 由 Pod 进程注入、不进沙箱子进程 env；非 loopback 的明文 `http://` 平台拒绝附带凭证。二者受各自 exec 命令门控制（`grant cmd pull` / `grant cmd push`）。
- **open**（设备端虚拟命令）：`open <path>` 或 `open --stdin` 用系统默认应用打开本地文件/目录（macOS `/usr/bin/open`、Windows `rundll32 url.dll,FileProtocolHandler`、Linux `xdg-open`），不经 shell。路径先按当前 cwd 解析并检查 FS 读权限；UI 的 `$fs.openNative` 经 stdin 发送原生路径，AI 与普通 exec 使用同一命令。

旧技能 provider、设备安装表、包根命令、旧通用媒体流、host 端 skill 命令与 fetch 通道已删除，没有兼容入口。
