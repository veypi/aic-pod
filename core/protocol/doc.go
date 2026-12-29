// Package protocol 是 aic 与 aic-pod 之间的线上契约。NATS 与 RTC 的传输外层信封
// 类型各自保留（NatsRequest 是带签名的外层包装，RtcRequest 是 RTC 帧载荷），但内层
// 工具 Request/Response 共用一套结构与统一协议标识：
//
//   - connect.go：协议版本与标签核心——ConnectProtocolVersion（完整版本标签，如 "aic/1"，
//     服务端最低要求）、ToolProtocol（主版本族标签，如 "aic/1"，工具信封 protocol 值与
//     HMAC 域前缀）、ConnectProtocolUpgradeCode、ConnectClientName / ParseConnectProtocolVersion
//     （CONNECT name "<label>/<instance>" 与完整标签互转）、版本标签校验与数值比较
//     （IsProtocolVersionLabel / CompareProtocolVersion / ProtocolVersionAtLeast）。
//   - tool.go：传输无关的工具请求/响应（Request/Response/Output/Fault/
//     FSInvocation{method,action,args}/ExecPayload）、错误模型（Fail/AsFault/
//     Reply）、身份与边界校验（ValidID/ValidName/Decode/NewID/MaxMessageBytes）。
//   - caller.go：已认证请求的调用者身份（Caller），经执行上下文传递。
//   - fs.go：FS 数据面类型（FSContract/FSPath/FSEntry/FSCondition、
//     FSResourceRef/FSMaxSafeInteger、FSFail/FSFault，以及 roots/list/find/
//     remove/copy/source 的类型化结果）。
//   - hosts_nats.go：NATS 签名外层信封（NatsRequest/NatsSubject/NatsSign/NatsVerify）：
//     内层 request.protocol 与 HMAC 前缀使用 ToolProtocol。
//   - hosts_rtc.go：RTC 工具帧（RtcRequest/RtcAuthResult，DataChannel 标签 RtcChannel =
//     "aic-tools"，工具 protocol 校验使用 ToolProtocol）与分块/字节上限常量。
//   - nearby.go：近场 BLE 外层配置协议常量 NearbyProtocol（"aic_nearby/1"）与 direct/attached 操作枚举
//     （外层配置协议与内层工具 ToolProtocol 分离）。
//   - rtc_ticket.go：RTC 直连票据（RtcTicket/SignRtcTicket/VerifyRtcTicket/
//     RtcDirectKey/NormalizeFingerprint 与租约常量）。
//   - rtc_signal.go：NATS 上的 RTC 信令信封（RtcSignal 与种类常量）。
//   - subject.go：NATS subject 构造（conn/caps/presence/rtc 族）与工具名常量。
//   - sign.go：工具请求签名根（DeriveKTool——HKDF info 常量 "aic/host/tool-request/v1"，
//     与对外标签解耦；sign_vectors_test.go 锁定）。
//   - host_id.go：36 位完整 Host 身份与 32 位 owner uid 校验。
//   - device_cred.go：静态设备凭证复合串（ComposeDeviceCredential/
//     ParseDeviceCredential——vbase 四段 credential + host_id 前缀）。
//   - caps.go：设备能力声明（Caps/DeviceInfo/FSCaps/MgmtCaps/TransportCaps）。
//   - path.go：路径可解析层（ResolvePath/NormalizeHostPath/SplitDriveRoot/
//     WinTmpToOS/WithinRoots——纯语法、双端结果一致；原生 OS 路径转换统一
//     用 vbox.HostPathToOS）。
package protocol
