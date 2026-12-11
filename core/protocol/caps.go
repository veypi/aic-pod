package protocol

// Caps 是 host 能力声明（§6.3 caps v2），随 host 每次连接/重连发布，
// 服务端以最近一次为准；host 离线即不可用，不依据过期 caps 转发。
type Caps struct {
	ToolProtocols []string    `json:"tool_protocols,omitempty"`
	HostID        string      `json:"host_id"`
	CredentialVer uint64      `json:"credential_ver"`
	AgentVersion  string      `json:"agent_version"`
	DeviceType    string      `json:"device_type,omitempty"`
	Hostname      string      `json:"hostname,omitempty"`
	DeviceInfo    *DeviceInfo `json:"device_info,omitempty"`
	FS            FSCaps      `json:"fs"`
	// Mgmt 分别声明已启动的 RTC / proxy 及开放命令；不包含凭据。
	Mgmt *MgmtCaps `json:"mgmt,omitempty"`
}

// TransportCaps declares one running command transport without credentials.
type TransportCaps struct {
	Enabled  bool     `json:"enabled"`
	Protocol string   `json:"protocol"`
	Commands []string `json:"commands"`
}

func (t TransportCaps) Supports(protocol, command string) bool {
	if !t.Enabled || t.Protocol != protocol {
		return false
	}
	if command == "" {
		return true
	}
	for _, c := range t.Commands {
		if c == command {
			return true
		}
	}
	return false
}

type MgmtCaps struct {
	Transports map[string]TransportCaps `json:"transports"`
}

// DeviceInfo 是 host 设备信息（连接时上报，用户不可编辑）。
type DeviceInfo struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	NumCPU int    `json:"num_cpu"`
}

// FSCaps 声明 fs 能力。Actions 为指针以严格区分三形态（§6.3）：
// nil（null/未声明）= 全部 action（v4.1 起全集 5 个：read/write/edit/ls/rg，
// cp/mv/rm 移入 exec 内建）；空数组 = 不支持 fs。
// MCP 起 FS 方法表为协议固定集，不再随 caps 逐项声明。
type FSCaps struct {
	Actions *[]string `json:"actions"`
}
