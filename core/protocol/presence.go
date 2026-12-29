package protocol

// AttachedPresence 是父客户端在自身 presence 中携带的一条附属通道状态。
// 只包含父 Relay 表中真实存在的通道；State == "ready" 时平台刷新附属在线与 Caps。
type AttachedPresence struct {
	HostID string `json:"host_id"`
	State  string `json:"state"`
	Caps   *Caps  `json:"caps"`
}
