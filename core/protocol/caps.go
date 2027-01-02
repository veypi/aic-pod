package protocol

// Caps 是 host 能力声明（§6.3 caps v2），随 host 每次连接/重连发布，
// 服务端以最近一次为准；host 离线即不可用，不依据过期 caps 转发。
// 脚本解释器方言（caps.exec_lang）：缺省/空 = vsh（存量 Pod/Desktop 零迁移）。
const (
	ExecLangVSH   = "vsh"
	ExecLangJS    = "js"
	ExecLangWebJS = "webjs"
	ExecLangCmd   = "cmd"
)

type Caps struct {
	ToolProtocols []string `json:"tool_protocols,omitempty"`
	HostID        string   `json:"host_id"`
	CredentialVer uint64   `json:"credential_ver"`
	// ClientVersion 是客户端自报软件版本（纯展示元数据，平台不解析、不校验格式、不据此门禁）。
	ClientVersion string      `json:"client_version"`
	DeviceType    string      `json:"device_type,omitempty"`
	Hostname      string      `json:"hostname,omitempty"`
	DeviceInfo    *DeviceInfo `json:"device_info,omitempty"`
	// ExecLang 声明 exec.script 的方言（"vsh" / "js" / "webjs" / "cmd" 单命令行分发），仅作脚本格式提示与预检分支。
	ExecLang string `json:"exec_lang,omitempty"`
	// UIBridge 声明本 host 支持统一界面控制（tabs 查询页面/窗口、ui 在指定 tab 执行 UI JS）。
	UIBridge bool   `json:"ui_bridge,omitempty"`
	FS       FSCaps `json:"fs"`
	// Mgmt 分别声明已启动的 RTC / proxy 及开放命令；不包含凭据。
	Mgmt *MgmtCaps `json:"mgmt,omitempty"`
}

// EffectiveExecLang 返回规范化方言：显式 "js" / "webjs" / "cmd" 原样返回，其余一律 vsh。
func (c Caps) EffectiveExecLang() string {
	switch c.ExecLang {
	case ExecLangJS:
		return ExecLangJS
	case ExecLangWebJS:
		return ExecLangWebJS
	case ExecLangCmd:
		return ExecLangCmd
	default:
		return ExecLangVSH
	}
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
