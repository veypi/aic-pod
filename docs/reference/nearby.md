# 客户端近场发现、配置交付与附属中继（hosts_nearby/1）

平台设备凭证规则见 aic `docs/reference/devices.md`。本文件只规定客户端发现/交付和父通道中继；**平台不感知 `hosts_nearby/1`，所有 Host 统一走 `/api/nc/ensure`。默认 TTL=0 自动派生，设备页主动正 TTL 设置独立 Key。**

## 1. 统一客户端能力

`core/nearby` 定义：

- `Transport`：同一个物理通道提供 `Scan` 与 `Open`。
- `Channel`：已打开通道上的 JSON `Exchange` 与 `Close`。
- `Service.Configure`：固定执行 `hello → 统一 ensure → apply`。
- `HTTPPlatform`：用登录 access token 调 `/api/nc/ensure`；TTL=0 派生，正 TTL 独立，不包含 nearby session 或设备证明概念。
- `Relay`：附属配置成功后保留 Channel，按已验签信封的真实 `host_id` 转发。

Desktop 进程内 Host 不需要 BLE，但仍使用同一个 ensure；只是发现与 apply 退化为进程内调用。新增传输不会新增平台接口。

直接设备 apply 后关闭近场通道并自行联网；附属设备保留通道。附属 Relay 查无目标时返回 unavailable，不在父设备执行。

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

## 3. iOS

`Features/Nearby` 包含：

- `NearbyFraming.swift`：纯分片/重组逻辑。
- `NearbyBLETransport.swift`：CoreBluetooth central；蓝牙状态、连接、写入和响应均有超时，回调切回 MainActor。
- `NearbyConfigurationService.swift`：与 Go Service 相同的 `hello → ensure → apply`，以及附属通道表。

页面桥新增 `capabilities.nearby=true`：

```js
await aicHost.nearby.scan(timeout)
await aicHost.nearby.configure({
  discovery_id, transport, device_uuid, name,
  mode: "direct", lifetime_seconds: 315360000,
  network: {ssid, password}
})
await aicHost.nearby.configure({..., mode: "attached", parent_host_id})
await aicHost.nearby.detach(hostID)
```

原生平台请求使用 `AuthManager.accessToken()` 与同源 Origin，登录 token 不进网页。Info.plist 声明蓝牙用途。

移动 JS Host 对带 `relay_host_id` 的信封使用 `natsRelayVerify`，再经原生方法 `nearby_relay` 调 `NearbyConfigurationService.relay`；直接信封仍走原执行路径。

验证：`mobile/ios/scripts/test-nearby.sh`。修改共享 JS Host 后执行 `mobile/host-runtime/npm run build` 并重新打包 App。

## 4. ESP32

- `aic_core` 提供 BLE 帧编解码和重组；主机测试含 ASan/UBSan。
- `components/aic_nearby` 是 NimBLE peripheral：首次启动生成并持久化设备 UUID，启用 LE Secure Connections 加密链路，PSRAM 优先保存重组缓冲。
- 主固件保留串口配置。直接 apply 校验设备 composite credential（派生或独立形状一致），保存 server/Wi-Fi/credential，待最后 BLE 响应发出后重启进入 NATS 直连。
- 当前 ESP 作为直接 Host；`relay` 明确返回 unsupported，不会假装执行附属请求。
- `sdkconfig.defaults` 开启 NimBLE、单连接与首选 512 MTU。构建不等于已刷机验收。

## 5. 安全边界

- `device_uuid` 和扫描结果不是认证依据；平台只信任当前登录用户的 ensure 授权。
- BLE 使用加密配对，但 Just Works 不提供 MITM 身份确认；首次绑定仍要求用户明确发起，不仅凭 RSSI 或 UUID 自动绑定。
- 配置与刷新故意不出示旧 credential，因此显式 TTL 会得到新独立 Key。日常有效凭证复用由 Host 客户端自己的登录恢复逻辑处理。
- 密钥签发成功、apply 丢失时，不保留双 Key 或自动回滚；重新执行统一 ensure 和交付，Host 身份保持不变。
