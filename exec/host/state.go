package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/veypi/aic-pod/core/cfg"
)

// State 是 host 会话的对外连接状态快照（2026-09-23「重连假成功」修复）：
// 界面与生命周期子命令读 $HOME/.aic/state.json 判真实连接，而不是「进程
// 存活 + key 非空」。后端在连接成功 / 断开 / 认证失败 / 退避重试失败时原子
// 更新；PID 供核对是否为当前进程所写（防陈旧文件误读）。
type State struct {
	PID       int    `json:"pid"`
	// Exe 是写入进程的可执行路径（os.Executable）：生命周期子命令据此核验
	// state.json 里的 pid 确实是 pod，无需调用 ps（沙箱里 ps 可能被拒）。
	Exe       string `json:"exe,omitempty"`
	// UI 表示该进程带桌面界面（aic start 的 GUI 形态）：aic status 据此区分，
	// 再次 aic start 时交给单实例锁唤起窗口而不是报「已在运行」。
	UI        bool   `json:"ui,omitempty"`
	Connected bool   `json:"connected"`
	HostID    string `json:"host_id,omitempty"`
	NATSURL   string `json:"nats_url,omitempty"`
	Version   string `json:"version,omitempty"`
	LastError string `json:"last_error,omitempty"`
	Retrying  bool   `json:"retrying,omitempty"`
	UpdatedAt string `json:"updated_at"`
}

// writeState 原子写状态快照（tmp + rename；失败静默——状态上报是尽力而为，
// 不阻塞/不打断连接主流程）。PID/UpdatedAt 由本函数统一填充。
func writeState(s State) {
	dir, err := cfg.StateDir()
	if err != nil {
		return
	}
	s.PID = os.Getpid()
	if exe, err := os.Executable(); err == nil {
		s.Exe = exe
	}
	s.UI = cfg.DeviceType == "desktop"
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	b, err := json.Marshal(s)
	if err != nil {
		return
	}
	p := filepath.Join(dir, "state.json")
	tmp := p + ".tmp"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, p)
}

// MarkStarted 记录执行层进程已启动（尚未连接平台）。只在连接事件写 state.json 时，
// 未绑定 / 连接中的实例对 aic status / stop 不可见；启动即落一份快照解决。
func MarkStarted(o cfg.Options) {
	writeState(State{HostID: hostIDOf(o.Key), Version: cfg.Version})
}

// ReadState 读取 $HOME/.aic/state.json；文件不存在或内容损坏时 ok=false。
// 供生命周期子命令（aic status / stop / restart）判定执行层实例与连接状态。
func ReadState() (State, bool) {
	dir, err := cfg.StateDir()
	if err != nil {
		return State{}, false
	}
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return State{}, false
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, false
	}
	return s, true
}

// NoteStartFailure 记录初次连接失败（退避重试期间桌面据此显示「未连接 +
// 原因（重试中）」而不是假「已连接」）。retrying=false = 永久错误中止重试。
func NoteStartFailure(o cfg.Options, err error, retrying bool) {
	if err == nil {
		return
	}
	writeState(State{HostID: hostIDOf(o.Key), Version: cfg.Version, LastError: err.Error(), Retrying: retrying})
}

// hostIDOf 从凭证首段解析 host_id（与 settings.BoundHostID 同口径；无凭证为空）。
func hostIDOf(key string) string {
	parts := strings.SplitN(strings.TrimSpace(key), ".", 4)
	if len(parts) == 4 {
		return parts[0]
	}
	return ""
}
