package protocol

const (
	// NearbyProtocol 是客户端近场发现与配置交付的通道协议版本。
	// 平台不感知此协议；设备注册与签钥统一走 /api/nc/ensure。
	NearbyProtocol = "hosts_nearby/1"

	NearbyOperationDirect   = "direct"
	NearbyOperationAttached = "attached"
)
