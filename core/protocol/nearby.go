package protocol

const (
	// NearbyProtocol 是客户端近场 BLE 外层配置帧（hello/apply/relay 的外层）的协议标识。
	// 平台不感知此协议；内层转发的工具请求/响应一律用 ToolProtocol，两者不混用同一字段。
	NearbyProtocol = "aic_nearby/1"

	NearbyOperationDirect   = "direct"
	NearbyOperationAttached = "attached"

	// DefaultIssueTTLSeconds 是 ttl_seconds=0 时客户端使用的默认期限（10 年）。
	// 新契约没有派生模式：顶级 Host 一律 Issue 稳定静态 Key，附属 Host 只 Ensure。
	DefaultIssueTTLSeconds int64 = 315360000
)
