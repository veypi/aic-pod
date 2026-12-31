# 客户端近场发现与 direct 配置（外层协议 `aic_nearby/1`）

本文规定客户端近场发现与 **direct** 配置交付契约。

> **外层与内层协议标签不要混淆**：
> - **外层 BLE 配置通道帧**的 `protocol` 字段恒为 `NearbyProtocol = "aic_nearby/1"`（`core/protocol/nearby.go`，iOS 常量 `nearbyProtocolVersion`，ESP 宏 `AIC_NEARBY_PROTOCOL`）。这是本地配网/中继传输协议，平台后端不解析它。
> - **内层工具请求与响应信封**（`relay` 里的 `nats_request` 与回包内层 `response`）的 `protocol` 字段恒为工具信封标签 **`ToolProtocol`（`"aic/1"`）**（规则与签名前缀见 [hosts-tools.md](hosts-tools.md)），签名只覆盖内层 `NatsRequest`，外层改名不影响内层已签名包。

顶级 Host 身份与凭证规则：先 `/api/link/ensure` 解析/创建 Host，再按需 `/api/link/issue` 获取**独立稳定 Key**。**attached（附属设备）当前未开放**：`Configure` 在打开通道前对 attached 模式直接返回 `unavailable`，平台也不接受附属 ready presence；本文提到的 Relay 仅为内部预留骨架。

## 1. 统一客户端能力

`core/nearby` 定义：

- `Transport`：同一物理通道提供 `Scan` 与 `Open`。
- `Channel`：已打开通道上的 JSON `Exchange` 与 `Close`。
- `Service.Configure`：direct 模式固定执行 `hello → ensure → issue（按需）→ apply`；每个外层请求的 `protocol` 都是 `NearbyProtocol`（`"aic_nearby/1"`），并校验 `hello` 与 `apply` 回包外层 `protocol` 也等于该值（Go 与 iOS Swift 均已校验）。
- `HTTPPlatform`：用原生侧登录 access token 调 `/api/link/ensure` 与 `/api/link/issue`：
  - `ensure` Body `{device_uuid, name, type, os, parent_host_id}` → 响应 `{host_id, host_ref, uid}`（不含凭证）。
  - `issue` Body `{host_id, ttl_seconds}`（`ttl_seconds=0` 客户端默认归一为 `315360000` 秒 = 10 年）→ 返回 `{host_id, host_ref, uid, key_id, version, expires_at, credential}`；`credential` 为 `<36位host_id>.<四段 credential>` composite。重复 Issue 只续期，不换 key_id/version/secret（期限只延长不缩短）。
- `Relay`：内部预留的 attached 中继骨架；当前 direct `Configure` 不把通道挂入 Relay，也不生成附属 ready presence。

Go Pod / Desktop 自身（顶级 Host）走 `core/creds.Ensure`：本地已有同一 `host_id`/`uid` 且 JWT `exp` 未到期（留安全余量）的 composite 时只复用不重复 Issue；本地缺失、归属变化或过期时才 Issue。Refresh 按原 JWT 的 `exp-iat` 保留剩余期限，缺失该信息才用 10 年默认值。

direct 设备 apply 后关闭近场通道并自行联网；返回给页面桥的配置结果 DTO **不包含 Credential**。

## 2. 外层 JSON 帧形状、BLE GATT 与分片

### 外层 JSON 操作与响应结构

所有外层请求和响应 JSON 都带 `"protocol": "aic_nearby/1"`（`NearbyProtocol`）：

- **`hello`**
  - 请求：`{"protocol":"aic_nearby/1", "op":"hello"}`
  - 响应：`{"protocol":"aic_nearby/1", "device_uuid":"...", "client_name":"...", "client_type":"...", "client_os":"..."}`（`device_uuid` 是稳定参考元数据，不是凭证；`client_version` 可选展示字段）
- **`apply`**
  - 请求：`{"protocol":"aic_nearby/1", "op":"apply", "server_origin":"...", "credential":"<36位host_id>.<四段>", "parent_host_id":"", "network":{"ssid":"...","password":"..."}}`（Wi-Fi 密码只在配置链路使用，不上传平台）
  - 响应：`{"protocol":"aic_nearby/1", "ok":true}`（失败时 `"ok":false, "error":"..."`）；客户端要求外层 `protocol` 匹配且 `ok == true`
- **`relay`**（内部预留的附属中继契约；当前 attached 暂停开放，ESP 为 direct Host 收到后返回内层 unsupported 错误）
  - 请求：`{"protocol":"aic_nearby/1", "op":"relay", "nats_request": <完整已签名 NatsRequest>}`——外层 `protocol` 是近场协议，内层 `nats_request` 保持原样签名载荷不被外层改写。
  - 响应：`{"protocol":"aic_nearby/1", "response": <完整 protocol.Response>}`——外层 `protocol` 仍是 `aic_nearby/1`；**工具回包整体嵌在 `response` 字段里**，其内部字段为 `response.protocol = "aic/1"`（`ToolProtocol`）、`response.request_id`、`response.result` 或 `response.error`。
  - Go 父端 `Relay.HandleNearbyNATS` 先检查外层 `envelope.protocol == NearbyProtocol` 且 `response != nil`，再检查内层 `response.protocol == ToolProtocol` 且 `response.request_id == 原请求 request_id`，任一不符返回 `internal` Fault，绝不把伪造内层包透传出去。
  - iOS 原生桥 `nearby_relay`（`NearbyConfigurationService.relay`）同样校验外层 `protocol` 并取出外层 `response` 字典返回给 JS；JS 侧随后校验内层 `protocol === TOOL_PROTOCOL` 与 `request_id`——**原生桥对 JS 的接口形状不变**。
- **未知 `op`**：响应 `{"protocol":"aic_nearby/1", "ok":false, "error":"unknown nearby operation"}`。

### BLE GATT UUID 与二进制分片

自定义 128 位 UUID：

- Service：`A1C00001-0000-4000-8000-000000000001`
- Command（加密写入）：`A1C00002-0000-4000-8000-000000000002`
- Response（通知）：`A1C00003-0000-4000-8000-000000000003`

完整 JSON 不假设能放进一个 ATT 包。每包为 8 字节头 + payload，整数大端：

```text
byte 0      version = 1
byte 1      reserved = 0
byte 2..3   message_id
byte 4..5   payload offset
byte 6..7   total message length
byte 8..    payload
```

约束：

- 消息长度 1–65535 字节；只接受同一 `message_id`、从 `offset` 0 开始严格连续的分片。乱序、越界、总长变化或超容量立即重置并拒绝；响应复用请求的 `message_id`。
- **没有 `prove` / 设备挑战证明**：发现通道不承担平台授权，登录用户在 `/api/link/ensure` + `/api/link/issue` 的签钥授权才是唯一平台授权点。

## 3. Desktop（macOS / Windows / Linux）

- `core/nearby/ble_native.go` 在 `aic_desktop` 构建 tag 下统一使用 `tinygo.org/x/bluetooth`：macOS 走 CoreBluetooth（CGO），Windows 走 WinRT（纯 Go），Linux 走 BlueZ D-Bus（纯 Go）。扫描按 Nearby Service UUID 过滤并去重；`Open` 完成连接、平台所需配对、GATT 发现与 Notify 订阅；Channel 串行 `Exchange`、按 MTU 分片并按 `message_id` 重组。
- 构建矩阵：仅 Darwin Desktop 以 `CGO_ENABLED=1` 编译 CoreBluetooth；Windows/Linux Desktop 与全部纯 Go CLI 保持 `CGO_ENABLED=0`。非 `aic_desktop` 构建使用明确 `unsupported` stub，`capabilities.nearby` 为 false，不携带原生蓝牙能力。
- **Windows 显式配对契约**（`pair_windows.go`，`CGO_ENABLED=0`，直接 `go-ole` / `winrt-go`）：
  - tinygo v0.17.0 WinRT 层只建 GattSession 不自动调 `PairAsync`，外设 Security Request 后写加密特征会被拒（ATT `0x05`）；非打包桌面进程调默认 `PairAsync()` 在 Just Works `ConfirmOnly` 下会立即返回失败。因此 `Open` 在 GATT 发现/订阅前用 `IDeviceInformationCustomPairing` 的 `PairAsync(ConfirmOnly)`，在 `PairingRequested` 回调中对 `ConfirmOnly` 执行 `Accept()`（仅当用户已在页面明确选择设备并发起配置）。
  - COM 配对序列在锁定 OS 线程上 `RoInitialize(MTA)` 执行，所有 COM 指针/out 参数做空检查；事件回调在完成后先注销再释放引用，异步等待支持 `context` 取消与 `IAsyncInfo.Cancel`（取消时不提前释放回调 handler）。
  - 若 `Exchange` 写仍遇 ATT `0x05`/`0x0F`（中心或外设残留陈旧 bond），自动 `UnpairAsync` + 重新 `runCustomPairAsync` 自愈一次并重发整组消息，失败则明确报错。
- **Windows 扫描收尾**：`BLETransport.Scan` 由单一协调器在底层 `adapter.Scan` 真正返回后再关闭结果通道并释放扫描锁，避免扫描刚结束立即 `Open` 撞 `bluetooth: a scan is already in progress`；扫描错误通过 `ScanError()` 返回给页面，不伪装成空列表。
- **GUI 与页面 API**：Desktop GUI 在支持原生蓝牙时声明 `capabilities.nearby`；页面经 `aicHost.nearby.scan/configure/detach`（或 `nearby_*` 方法）调用，原生侧从当前登录会话取 access token 发平台请求，网页不读取 token。`nearby_scan` 默认 5 秒（1–30 秒），`nearby_configure` 默认 `mode: "direct"`。页面提供**可编辑的「服务器地址」输入框**：Desktop 只把 loopback 对应的私网 IPv4 作为初始建议（`app_info.nearby_server_origin`），用户必须能覆盖为实际内网域名或入口 IP；最终 `server_origin` 严格按用户输入校验下发。
- **通道生命周期**：`nearbyController` 当前只执行 direct；切服、登出、退出会关闭并清理原生通道。Scan 与 Open 由 transport 统一协调，`Close` 可立即唤醒在途 `Exchange`，长请求只服从调用方 context/deadline（无写死的短超时硬砍长任务）。
- macOS 蓝牙用途说明在 `mygo.json` 的 `NSBluetoothAlwaysUsageDescription`。Darwin 若在 GATT discovery 前返回零值 Device 断连，错误提示保留该阶段并提示「若设备刚重置或重刷过固件，请先在系统蓝牙设置中忽略旧配对后重试」。
- **验证现状（截至本版）**：Windows 原生路径已从解绑状态实测自动 `PairAsync` 配对 + GATT 发现 + 加密 `hello` 通过；macOS Nearby 与 ESP direct Host 已实机验证。完整 Windows Desktop 页面 apply 闭环与 Linux Desktop BLE 实机验收仍列入 [../development/todo.md](../development/todo.md)。跨平台 tagged 编译与单测可本地跑，但不能冒充实机验收。

## 4. iOS

`mobile/ios/IvecAI/Features/Nearby/`：

- `NearbyFraming.swift`：纯分片/重组逻辑。
- `NearbyBLETransport.swift`：CoreBluetooth central；每个 BLEChannel 独立持有 GATT 特征、写 continuation、响应表和重组器，关闭一个 peripheral 不影响其他通道。
- `NearbyConfigurationService.swift`：与 Go Service 相同的 direct `hello → ensure → issue → apply`；显式校验并透传 `server_origin`，确保平台请求与下发给设备的 `server_origin` 指向同一平台地址。

iOS 页面桥 `capabilities.nearby = true`，示例：

```js
await aicHost.nearby.scan(timeout) // timeout 单位秒，可省略默认 5
await aicHost.nearby.configure({
  discovery_id, transport, device_uuid, name,
  mode: "direct", lifetime_seconds: 315360000, // lifetime_seconds 可选；客户端 issue 有默认值
  server_origin: "https://example.com",
  network: {ssid, password}
})
```

原生平台请求使用 `AuthManager.accessToken()` 与同源 `Origin` 头，登录 token 不进网页。`Info.plist` 声明 `NSBluetoothAlwaysUsageDescription`（以及既有蓝牙用途说明）。移动 JS Host 内部保留的 `nearby_relay` / `nearby_attached` 原生字段当前不形成平台附属在线投影；不开放 `nearby_configure(mode:"attached")`。

验证脚本：`mobile/ios/scripts/test-nearby.sh`。修改共享 JS Host 源码后须在 `mobile/host-runtime/` 执行 `npm run build` 生成新的内联 HTML 并重打 App 包。

## 5. ESP32

- `esp/components/aic_core`：提供 BLE 帧编解码与重组；主机测试含 ASan/UBSan（脚本 `esp/tests/run_host_tests.sh`）。
- `esp/components/aic_nearby`（NimBLE peripheral）：
  - **稳定设备身份**：设备 UUID 由 EFUSE MAC 与固定命名空间经 SHA-256 派生为 UUIDv8，并持久化校验。同一芯片清空 NVS 后恢复同一 `device_uuid`（同芯片重刷不换新身份）；不同芯片刷同一 factory 镜像也不会共享 UUID。
  - **广播**：主广播只放 flags + 128 位 Service UUID（完整设备名放 Scan Response，避免超过 31 字节传统广播上限而不广播）。
  - **配对与安全恢复**：启用加密链路；每次 `BLE_GAP_EVENT_CONNECT` 成功后主动 `ble_gap_security_initiate()`（Security Request），避免中心端 CoreBluetooth/WinRT 在恢复加密前卡 `Write()`。`BLE_GAP_EVENT_REPEAT_PAIRING` 只接受不降低密钥长度、认证或 Secure Connections 等级的新绑定，删除冲突旧 bond 后重试；否则忽略。
  - **绑定表保护**：必须设置 `ble_hs_cfg.store_status_cb = ble_store_util_status_rr`（NimBLE 默认 NULL 时满表拒绝新中心配对），`CONFIG_BT_NIMBLE_MAX_BONDS=8`，`BT_NIMBLE_NVS_PERSIST=y` 开启绑定持久化。
- **内存约束**：`BT_NIMBLE_MEM_ALLOC_MODE_EXTERNAL=y` 让 NimBLE host 缓冲优先用 PSRAM（任务 TCB 保持内部 RAM）；BLE 任务/NVS flash 操作相关栈遵守固件 PSRAM/内部 RAM 分工（见 `esp/README.md`）。
- **配网流程**：主固件同时保留串口 REPL 配置。direct 模式经 BLE 拿到 composite credential 后，`apply` 校验凭证形状并保存 server/Wi-Fi/credential，待最后 BLE 响应发出后延时重启进入自己的 NATS 连接。ESP 当前作为顶级 direct Host，收到 `relay` 明确返回 `unsupported`。

出厂清空 NVS 或刷空 factory 镜像会有意删除设备侧配对信息：若中心端保留旧 bond 并报 `Peer removed pairing information`，用户必须先在中心系统蓝牙设置中忽略/忘记旧设备再重新配置，应用不应绕过系统配对状态。

## 6. 安全边界

- `device_uuid`、MAC 与扫描 RSSI 都不是认证依据；平台只信任当前登录用户的 ensure/issue 授权。BLE Just Works 加密配对不提供 MITM 身份确认，首次绑定必须由用户在页面明确选择设备发起，不凭信号强度自动配对。
- Credential 只在原生配置链路与设备安全存储/NVS 间流转：Go/iOS `Configure` 返回给网页的 DTO 均不含 Credential，Wi-Fi 密码也不写平台。
- 重复 Issue 只续期并保持同一 key_id/version/secret；只有用户显式 Reset 才增加 version 并更换 secret，旧版本连接随之失效。
- 若「密钥签发成功但最终 apply 响应丢失」：不做双 Key 自动回滚，用户重新执行一次 direct 配置即可；因 Issue 幂等，Host 身份与 Key 保持不变（只续期）。
