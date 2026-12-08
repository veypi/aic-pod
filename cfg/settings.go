// 本机设置面（原 settings 包，2026-10-06 批次 6 §4 并入 cfg——cfg 负责
// 配置的读取、校验、修改与原子保存）：
//   - cli 的 `aic config get|set` 子命令（Electron 设置窗口经主进程 spawn 调用）
//   - 读写同一份 config.yaml；Apply 只落盘，生效由调用方重启后端进程完成
package cfg

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SettingsView 是设置面读视图（含 key——设置窗口需显示当前凭证；仅本机同用户进程可见）。
type SettingsView struct {
	Version string `json:"version"`
	Host    string `json:"host"`
	Key     string `json:"key"`
	WorkDir string `json:"work_dir"`
	// IndexDisabled / IndexMaxBytes 是常驻索引的两个旋钮：总开关与内容预算。
	IndexDisabled bool  `json:"index_disabled"`
	IndexMaxBytes int64 `json:"index_max_bytes"`
	// Walk* 是目录遍历/索引的三条跳过规则的旋钮（见 walkrules）。
	WalkIgnoreDirs  []string `json:"walk_ignore_dirs"`
	WalkMaxChildren int      `json:"walk_max_children"`
	WalkMaxDepth    int      `json:"walk_max_depth"`
	ExecTimeout     string   `json:"exec_timeout"`
	HomePath        string   `json:"home_path"`
	ExecPolicy      string   `json:"exec_policy"`
	ExecRules       []string `json:"exec_rules"`
	FsPolicy        string   `json:"fs_policy"`
	FsRules         []string `json:"fs_rules"`
	NetPolicy       string   `json:"net_policy"`
	NetRules        []string `json:"net_rules"`
	SshPolicy       string   `json:"ssh_policy"`
	SshRules        []string `json:"ssh_rules"`
}

// SettingsSnapshot 返回当前有效配置（cfg.Global：启动解析值；caller 需已 cfg.Load）。
// 坏授权字段保持原样可见（供显式修复），不显示成已归一化的策略。
// 隐藏配置（no_sandbox 等）不在此视图——仅配置文件/flag/env 可配。
func SettingsSnapshot() *SettingsView {
	o := Global
	return &SettingsView{Version: Version,
		Host: o.Host, Key: o.Key, WorkDir: o.WorkDir,
		IndexDisabled: o.IndexDisabled, IndexMaxBytes: o.IndexMaxBytes,
		WalkIgnoreDirs: o.WalkIgnoreDirs, WalkMaxChildren: o.WalkMaxChildren, WalkMaxDepth: o.WalkMaxDepth,
		ExecTimeout: o.ExecTimeout,
		HomePath:    o.NormalizedHomePath(),
		ExecPolicy:  o.ExecPolicy, ExecRules: o.ExecRules,
		FsPolicy: o.FsPolicy, FsRules: o.FsRules,
		NetPolicy: o.NetPolicy, NetRules: o.NetRules,
		SshPolicy: o.SshPolicy, SshRules: o.SshRules}
}

// SettingsUpdate 是设置面写请求白名单（host/work_dir/exec_timeout/home_path
// 与授权键可写；key 不走这里——只走 bind/unbind 子命令）。
// browser_* 自 v6 P5 起随拆包删除（browser 是 skill 包，配置 = 包内默认 +
// AIC_BROWSER_* env）。
// 隐藏配置（no_sandbox 等）不可经此修改，只能改配置文件。
// 授权键：exec 保持 policy/deny/allow；fs/net/ssh 为 policy + 有序规则表 rules
// （permanent grant 直接追加在 rules 表尾，无独立键）。policy 空串 = 不改；
// 列表 nil = 不改（保持现状），非 nil（含空数组）= 整体替换——空数组即清空，
// 也是撤销 grant --permanent 条目的出口（删行即撤销）。
// host / work_dir / exec_timeout 空串 = 不改（部分提交只写要改的项）；home_path
// 空串 = 恢复默认首页 "/"。
type SettingsUpdate struct {
	Host    string `json:"host"`
	WorkDir string `json:"work_dir"`
	// IndexDisabled 是常驻索引总开关（true = 不建索引，rg 每次实时走盘）。
	// nil = 不改。
	IndexDisabled *bool `json:"index_disabled"`
	// IndexMaxBytes 是内容索引预算（字节）。nil = 不改；-1 = 只索引文件名；
	// 0 = 恢复默认（192MB）。
	IndexMaxBytes *int64 `json:"index_max_bytes"`
	// WalkIgnoreDirs 是自定义忽略目录清单（整体替换；nil = 不改）。
	// WalkMaxChildren / WalkMaxDepth 是规模限制（nil = 不改；0 = 恢复缺省）。
	WalkIgnoreDirs  *[]string `json:"walk_ignore_dirs"`
	WalkMaxChildren *int      `json:"walk_max_children"`
	WalkMaxDepth    *int      `json:"walk_max_depth"`
	ExecTimeout     string    `json:"exec_timeout"`
	HomePath        string    `json:"home_path"`
	ExecPolicy      string    `json:"exec_policy"`
	ExecRules       *[]string `json:"exec_rules"`
	FsPolicy        string    `json:"fs_policy"`
	FsRules         *[]string `json:"fs_rules"`
	NetPolicy       string    `json:"net_policy"`
	NetRules        *[]string `json:"net_rules"`
	SshPolicy       string    `json:"ssh_policy"`
	SshRules        *[]string `json:"ssh_rules"`
}

// authCfg 把本次提交的授权字段收成校验快照：nil 列表 = 不改（校验时视为空表），
// 空 policy = 不改。
func (u *SettingsUpdate) authCfg() AuthCfg {
	list := func(p *[]string) []string {
		if p == nil {
			return nil
		}
		return *p
	}
	return AuthCfg{
		ExecPolicy: u.ExecPolicy, ExecRules: list(u.ExecRules),
		FsPolicy: u.FsPolicy, FsRules: list(u.FsRules),
		NetPolicy: u.NetPolicy, NetRules: list(u.NetRules),
		SshPolicy: u.SshPolicy, SshRules: list(u.SshRules),
	}
}

// Apply 校验并持久化设置：基于文件配置落盘（flag/env 启动覆盖不落盘）。
// 只写 config.yaml，不碰运行中进程的内存态——生效由调用方重启后端完成。
// 表单校验只拦本次提交的值；文件里已有的内容不构成保存门——保存永远落盘
// （坏内容的可见性由运行时 INVALID 标记与工具门控承担）。
func (u *SettingsUpdate) Apply() error {
	unlock := LockUpdate()
	defer unlock()
	if s := strings.TrimSpace(u.ExecTimeout); s != "" {
		if _, err := time.ParseDuration(s); err != nil {
			return &InvalidArg{Field: "exec_timeout", Reason: err.Error()}
		}
	}
	// 本次提交内容的表单校验（值域/语法）；不拦文件里已有的内容。
	if err := u.authCfg().Validate(); err != nil {
		var field *AuthFieldError
		if errors.As(err, &field) {
			return &InvalidArg{Field: field.Field, Reason: field.Err.Error()}
		}
		return err
	}
	fileCfg, err := LoadFile()
	if err != nil {
		return err
	}
	if h := strings.TrimSpace(u.Host); h != "" {
		fileCfg.Host = h
	}
	// work_dir：~ 展开 + 归一绝对路径 + 有效性校验，落盘即真实路径
	//（Go exec 不做 shell 展开，设置面填 ~/test 会因路径不存在导致所有 exec 失败）
	// 空串 = 不改（部分提交不得清空已有工作目录）。
	if wd := strings.TrimSpace(u.WorkDir); wd != "" {
		wd = ExpandHome(wd)
		abs, err := filepath.Abs(wd)
		if err != nil {
			return &InvalidArg{Field: "work_dir", Reason: err.Error()}
		}
		st, err := os.Stat(abs)
		if err != nil || !st.IsDir() {
			return &InvalidArg{Field: "work_dir", Reason: "not a directory: " + abs}
		}
		fileCfg.WorkDir = abs
	}
	if u.IndexDisabled != nil {
		fileCfg.IndexDisabled = *u.IndexDisabled
	}
	if u.IndexMaxBytes != nil {
		bytes := *u.IndexMaxBytes
		if bytes < -1 {
			return &InvalidArg{Field: "index_max_bytes", Reason: "must be -1 (file names only), 0 (default) or a positive byte count"}
		}
		fileCfg.IndexMaxBytes = bytes
	}
	if u.WalkIgnoreDirs != nil {
		dirs := make([]string, 0, len(*u.WalkIgnoreDirs))
		for _, name := range *u.WalkIgnoreDirs {
			name = strings.TrimSpace(name)
			if name == "" || strings.ContainsAny(name, "/\\") {
				return &InvalidArg{Field: "walk_ignore_dirs", Reason: "must be plain directory names (no path separators)"}
			}
			dirs = append(dirs, name)
		}
		fileCfg.WalkIgnoreDirs = dirs
	}
	if u.WalkMaxChildren != nil {
		if *u.WalkMaxChildren < 0 {
			return &InvalidArg{Field: "walk_max_children", Reason: "must be 0 (default) or a positive limit"}
		}
		fileCfg.WalkMaxChildren = *u.WalkMaxChildren
	}
	if u.WalkMaxDepth != nil {
		if *u.WalkMaxDepth < 0 {
			return &InvalidArg{Field: "walk_max_depth", Reason: "must be 0 (default) or a positive limit"}
		}
		fileCfg.WalkMaxDepth = *u.WalkMaxDepth
	}
	// 空串 = 不改（部分提交不得把 exec_timeout 回落成默认）。
	if et := strings.TrimSpace(u.ExecTimeout); et != "" {
		fileCfg.ExecTimeout = et
	}
	u.applyAuth(fileCfg)
	// home_path：必须以单个 / 开头（// 开头是协议相对 URL，拼接后会跳转到别的站点，拒绝）
	if hp := strings.TrimSpace(u.HomePath); hp != "" {
		if !strings.HasPrefix(hp, "/") || strings.HasPrefix(hp, "//") {
			return &InvalidArg{Field: "home_path", Reason: "must be a path starting with / (e.g. / or /a)"}
		}
		fileCfg.HomePath = hp
	} else {
		fileCfg.HomePath = "/" // 清空 = 恢复默认首页
	}
	return Save(fileCfg)
}

// InvalidArg 是设置面参数错误（前端按 field/reason 展示）。
type InvalidArg struct {
	Field  string
	Reason string
}

func (e *InvalidArg) Error() string { return "invalid " + e.Field + ": " + e.Reason }

func (u *SettingsUpdate) applyAuth(o *Options) {
	for _, field := range []struct {
		value  string
		target *string
	}{
		{u.ExecPolicy, &o.ExecPolicy}, {u.FsPolicy, &o.FsPolicy},
		{u.NetPolicy, &o.NetPolicy}, {u.SshPolicy, &o.SshPolicy},
	} {
		if field.value != "" {
			*field.target = field.value
		}
	}
	for _, field := range []struct{ value, target *[]string }{
		{u.ExecRules, &o.ExecRules},
		{u.FsRules, &o.FsRules},
		{u.NetRules, &o.NetRules},
		{u.SshRules, &o.SshRules},
	} {
		if field.value != nil {
			*field.target = *field.value
		}
	}
}

// BoundHostID 从凭证首段解析 host_id（与连接状态无关）。
// 凭证形态（device-key-migration）：<host_id>.<vbase 四段 credential>——首段切割。
func BoundHostID(credential string) string {
	hostID, _, ok := strings.Cut(strings.TrimSpace(credential), ".")
	if !ok {
		return ""
	}
	return hostID
}
