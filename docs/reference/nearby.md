# 客户端近场发现与 direct 配置（hosts_nearby/1）

本文件规定客户端发现与 direct 配置交付。顶级 Host 先 `/api/nc/ensure` 再 `/api/nc/issue` 获取独立稳定 Key。**attached 当前未开放**：Configure 在打开通道前直接返回 unavailable，平台也不接受附属 ready presence。

## 1. 统一客户端能力

`core/nearby` 定义：

- `Transport`：同一个物理通道提供 `Scan` 与 `Open`。
- `Channel`：已打开通道上的 JSON `Exchange` 与 `Close`。
- `Service.Configure`：固定执行 `hello → ensure → (direct 模式 issue) → apply`。
- `HTTPPlatform`：用登录 access token 调 `/api/nc/ensure`（Body `{device_uuid,name,type,os,parent_host_id}` → `{host_id,host_ref,uid}`）与 `/api/nc/issue`（Body `{host_id,ttl_seconds}`，`ttl_seconds=0` 客户端默认 `315360000`=10 年 → 返回 `<36位host_id>.<VBase四段>` composite credential）；重复 Issue 不换 key/version/secret。
- `Relay`：仅为内部保留的后续 attached 实现基础；当前 Configure 不会把通道挂入 Relay 或生成 ready presence。

Desktop 自身（顶级 Host）走 `core/creds.Ensure`：本地已有同一 `host_id`/`uid` 且 JWT 未过期的 Credential 时只 Ensure 不 Issue；首次、归属变化或过期时才 Issue。Refresh 按原 JWT 的 `exp-iat` 保留期限，缺失该信息才使用 10 年默认值。

直接设备 apply 后关闭近场通道并自行联网；返回给页面的配置结果不含 Credential。

## 2. BLE GATT 与分片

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

消息 1–65535 字节；只接受同一 message_id、从 offset 0 开始的连续分片。乱序、越界、总长变化或超容量立即重置并拒绝。响应复用请求的 message_id。

操作：

- `hello`：返回 `protocol/device_uuid/client_name/client_type/client_os`；`device_uuid` 只是幂等参考，不是凭证。
- `apply`：传 `server_origin/credential/parent_host_id/network`；网络密码只在客户端与设备的配置链路使用，不写平台。
- `relay`：传已验签 `nats_request`，子设备返回同 `hosts_nats/3` request_id 的 Response。

没有 `prove`：发现通道不承担平台授权，登录用户统一 ensure 才是签钥授权点。

## 3. Desktop（macOS / Windows / Linux）

- `core/nearby/ble_native.go` 在 `aic_desktop` 构建 tag 下统一使用 Go `tinygo.org/x/bluetooth`：macOS 经 CoreBluetooth/cbgo，Windows 经 WinRT，Linux 经 BlueZ D-Bus。扫描按 Nearby Service UUID 过滤去重；Open 完成连接、（仅 Windows）显式配对、GATT 发现与 Notify 订阅；Channel 串行 Exchange，按 MTU 分片并按 message ID 重组。
- Windows 显式配对由 `pair_windows.go` 实现（`CGO_ENABLED=0`，直接使用 `go-ole` 与 `winrt-go`，vtable/IID 对照官方 WinMD）：WinRT 不会在外设 Security Request 后可靠完成配对，tinygo v0.17.0 也不调用 `PairAsync`，直接写 `WRITE_ENC` 特征值会被 NimBLE 以 ATT `0x05` 拒绝（链路未加密且 ESP32 无对端 bond LTK）。实测非打包桌面进程调默认 `PairAsync()`（含 `PairWithProtectionLevelAsync(None/Encryption)`）会在 BLE Just Works 的 `ConfirmOnly` 仪式下 7–31ms 内立即返回 `Failed(19)`；必须走 `Pairing.Custom`（`IDeviceInformationCustomPairing`）的 `Custom.PairAsync(ConfirmOnly)`，并在 `PairingRequested` 事件回调里对 `ConfirmOnly`（kind=1）调用 `Accept()`（其它配对仪式不自动接受）。用户已在页面明确选择设备并点击「配置并添加」，回调 `Accept` 即该次选择的确认。`Open` 在 GATT 发现/订阅前经 `BluetoothLEDevice → IBluetoothLEDevice2.DeviceInformation → IDeviceInformation2.Pairing` 检查 `IsPaired`（新句柄读取；配对结果以 `PairAsync` 的 `DevicePairingResult.Status` 为准，同句柄 `IsPaired` 有属性快照缓存）。WinRT COM 配对序列在 `LockOSThread` 锁定的 OS 线程上统一 `RoInitialize(MTA)` 后执行；`GetResults` 与 vtable out 指针均做空值检查；`PairingRequested` handler 在完成后先 `RemovePairingRequested` 再 `Release`。Exchange 写遇 ATT `0x05`/`0x0F` 时经 `IDeviceInformationPairing2.UnpairAsync` + 同一 `runCustomPairAsync` 自愈一次并重发整组消息。异步等待支持 context 取消并调用 `IAsyncInfo.Cancel`；取消时不提前释放完成回调 handler，交由 WinRT 后续回调回收以避免悬垂指针。macOS/Linux pairer 为 nil，沿用原平台自动配对行为。
- Windows 扫描收尾：`StopScan` 在 WinRT 下只是异步发起 `watcher.Stop()`，原生 `adapter.Scan` 要等 Stopped 事件后才返回并清空内部 watcher。`BLETransport.Scan` 改由单一 coordinator 在 `adapter.Scan` 真正返回后再写 `ScanError`、关闭 `done/out` 并释放 `openMu/scanMu`，避免扫描页面一结束立即 `Open` 时撞 `bluetooth: a scan is already in progress`。
- 仅 Darwin Desktop 以 `CGO_ENABLED=1` 编译 CoreBluetooth；Windows/Linux Desktop 与全部纯 Go CLI 保持 `CGO_ENABLED=0`。无 `aic_desktop` 的构建使用明确 unsupported stub，不携带原生蓝牙能力。
- GUI 声明 `capabilities.nearby`，页面 API 与下方 iOS 示例一致：`nearby_scan` 默认 5 秒（1–30 秒），`nearby_configure` 默认 direct，平台请求从原生会话取 access token，网页不读取 token。Windows/Linux 的原生扫描在后台阻塞到 StopScan，GUI 在结果关闭后读取 `ScanError()`，启动/扫描错误不会伪装为空设备列表。页面提供可编辑的“服务器地址”：Desktop 只把 loopback 对应的私网 IPv4 作为初始建议（保留端口与路径），用户可以覆盖为实际内网域名或入口 IP；最终 `server_origin` 严格按输入框值校验并下发，不把猜测的地址当成事实。
- `nearbyController` 当前只执行 direct 配置；切服、登出、退出会清理原生通道。Scan 与 Open 由 transport 统一协调，Close 可以立即唤醒在途 Exchange，长请求只服从调用方 context/deadline。
- macOS 用途说明位于 `mygo.json` 的 `NSBluetoothAlwaysUsageDescription`。Darwin 若在 GATT discovery 前返回零值 Device，错误提示会保留该阶段并补充“设备重置/刷机后先在系统蓝牙设置中忘记旧配对再重试”的恢复路径；不会把所有断连都直接断言为配对失效。验证包括普通 stub 测试、三端 tagged 编译、Darwin race 与各平台实机扫描/配置；交叉编译不冒充实机验收。Windows 实机已验证（2026-12-29，板子 Host `0016`，地址 `B8:1F:3F:B1:6F:8A`）：先经 `UnpairAsync` 解绑回未配对状态，再用全新进程执行生产代码 `Open`（自动 `runCustomPairAsync` 配对 + GATT 发现 + Notify 订阅，3.685s 通过）与加密 `hello` Exchange（28ms 返回 `hosts_nearby/1` 与正确 `device_uuid`），无需弹窗手动点击。此前怀疑「固件满 bond 表导致 PairAsync 失败」已用 esptool 只读导出 NVS 证伪：板子 `nimble_bond` 命名空间当时仅 `peer_sec_1`/`our_sec_1` 一条 bond（远低于 `MAX_BONDS=3`）。另查明固件确实漏设 `ble_hs_cfg.store_status_cb`（NimBLE 默认 NULL 时满表必拒新配对）且 `MAX_BONDS=3` 偏小，已在固件补上官方 round-robin 回调 `ble_store_util_status_rr` 并将 `MAX_BONDS` 调至 8 作为预防加固（预防后续第 4 个以上中心配对失败，非本次 Windows 失败的根因，不刷固件 Windows 已可用）。完整桌面端 `hello → ensure/issue → apply` 仍须在重新构建的 Windows Desktop 里实测一次。

## 4. iOS

`Features/Nearby` 包含：

- `NearbyFraming.swift`：纯分片/重组逻辑。
- `NearbyBLETransport.swift`：CoreBluetooth central；每个 BLEChannel 独立持有 GATT 特征、写 continuation、响应表和分片重组器，关闭一个 peripheral 不影响其他通道。
- `NearbyConfigurationService.swift`：与 Go Service 相同的 direct `hello → ensure → issue → apply`；显式校验并透传 `server_origin`，ensure/issue 与设备 apply 使用同一目标平台。

页面桥新增 `capabilities.nearby=true`：

```js
await aicHost.nearby.scan(timeout)
await aicHost.nearby.configure({
  discovery_id, transport, device_uuid, name,
  mode: "direct", lifetime_seconds: 315360000,
  server_origin: "https://example.com",
  network: {ssid, password}
})
```

原生平台请求使用 `AuthManager.accessToken()` 与同源 Origin，登录 token 不进网页。Info.plist 声明蓝牙用途。移动 JS Host 的 `nearby_attached` 当前不会形成平台在线投影；不开放 `nearby_configure(mode:"attached")`。

验证：`mobile/ios/scripts/test-nearby.sh`。修改共享 JS Host 后执行 `mobile/host-runtime/npm run build` 并重新打包 App。

## 5. ESP32

- `aic_core` 提供 BLE 帧编解码和重组；主机测试含 ASan/UBSan。
- `components/aic_nearby` 是 NimBLE peripheral：设备 UUID 由 EFUSE MAC 与固定命名空间经 SHA-256 派生为 UUIDv8，并持久化校验；同一芯片清空 NVS 后仍恢复相同身份，不同芯片刷入同一 factory 镜像也不会共享 Host。启用 LE Secure Connections 加密链路，PSRAM 优先保存重组缓冲。当前 IDF 的 `nimble_port_init` 一次完成 controller init/enable、HCI 与 host 初始化，随后才能注册 GATT；外层不要再分别调用 `esp_bt_controller_*` 或 `esp_nimble_hci_init`，否则重复初始化会在广播前返回 `ESP_ERR_INVALID_STATE`。每次 `BLE_GAP_EVENT_CONNECT` 成功后调用 `ble_gap_security_initiate()`：peripheral 主动发 Security Request，已配对中心重连时先恢复加密，避免 CoreBluetooth 卡死在加密特征的 `Write()`；`BLE_GAP_EVENT_ENC_CHANGE` 记录 status/encrypted。`BLE_GAP_EVENT_REPEAT_PAIRING` 不允许密钥长度、认证或 Secure Connections 降级；满足同级或更强的新绑定时删除冲突旧 bond 并返回 `BLE_GAP_REPEAT_PAIRING_RETRY`，否则 `IGNORE`，解决仅一端忘记配对造成的永久写入等待。
- 主固件保留串口配置。直接（顶级）设备经 Ensure + Issue 拿到独立 composite credential 后，apply 校验其形状并保存 server/Wi-Fi/credential，待最后 BLE 响应发出后重启进入自己的 NATS 连接。
- 当前 ESP 作为直接 Host；`relay` 明确返回 unsupported，不会假装执行附属请求。
- `sdkconfig.defaults` 开启 NimBLE、单连接、首选 512 MTU、`BT_NIMBLE_MEM_ALLOC_MODE_EXTERNAL` 与 `BT_NIMBLE_NVS_PERSIST=y`，`MAX_BONDS=8` 并设置 `ble_hs_cfg.store_status_cb = ble_store_util_status_rr`（必须设置，否则满表时新中心配对被直接拒绝）；BLE host 缓冲放 PSRAM，任务 TCB 保持内部 RAM，配对绑定必须跨重启保存，否则中心端仍保留旧配对时，设备重启后会以 `Peer removed pairing information` 拒绝连接。出厂清空 NVS 也有意删除设备侧配对：中心端必须忽略/忘记旧设备后重新配对，应用不能也不应绕过该安全状态。主广播只放 flags + Service UUID，完整设备名放 Scan Response，避免 flags + 128 位 UUID + 名称超过 31 字节后无法开始广播。构建不等于已刷机验收。

## 6. 安全边界

- `device_uuid` 和扫描结果不是认证依据；平台只信任当前登录用户的 ensure 授权。
- BLE 使用加密配对，但 Just Works 不提供 MITM 身份确认；首次绑定仍要求用户明确发起，不仅凭 RSSI 或 UUID 自动绑定。
- 重复 Issue 只续期并保持同一 key_id/version/secret，未过期期限只延长不缩短，过期也不另建 Key；只有用户显式 Reset 才增加 version 并更换 secret。Credential 只在原生配置链路写回设备，Go/iOS Configure 返回给页面的 DTO 均不包含 Credential。
- 密钥签发成功、apply 丢失时，不保留双 Key 或自动回滚；重新执行统一 ensure 和交付，Host 身份保持不变。
