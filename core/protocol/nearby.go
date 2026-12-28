package protocol

const (
	// NearbyProtocol 是客户端近场发现与配置交付的通道协议版本。
	// 平台不感知此协议；Host 注册走 /api/nc/ensure，顶级 Key 签发走 /api/nc/issue。
	NearbyProtocol = "hosts_nearby/1"

	NearbyOperationDirect   = "direct"
	NearbyOperationAttached = "attached"

	// DefaultIssueTTLSeconds 是 ttl_seconds=0 时客户端使用的默认期限（10 年）。
	// 新契约没有派生模式：顶级 Host 一律 Issue 稳定静态 Key，附属 Host 只 Ensure。
	DefaultIssueTTLSeconds int64 = 315360000
)
