// Copyright (C) 2025 veypi <i@veypi.com>
// Distributed under terms of the MIT license.

// Package cfg 是 aic-pod 的配置中心（cli/desktop 共用同一份配置）：
// Options 结构体 + Global 全局有效配置，落盘 $HOME/.aic/config.yaml。
package cfg

import (
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"github.com/veypi/vigo/flags"
	"gopkg.in/natefinch/lumberjack.v2"
)

// DefaultHost 是默认平台地址。
const DefaultHost = "https://ivec-ai.com"

// Version 客户端版本：Makefile -X github.com/veypi/aic-pod/cfg.Version 注入 git
// 版本，未注入时以此兑底。发版只改本变量；desktop 版本由构建同步。
var Version = "v0.12.0"

// DeviceType 客户端类型（cli/desktop），启动时固定（desktop main 覆盖为 "desktop"）。
var DeviceType = "cli"

// PreinstalledCommandPackages 是官方预装包清单：随发行携带设备程序（Desktop 的
// resources/skill-bin / CLI 的 aic-skill-bin-*.tar.gz），启动定版到
// ~/.aic/packages/<id>，用户无需 commands install 与 Go 工具链。
//
// 一处事实源：pod 启动定版（libs/host/command_preinstall.go）与 Desktop 首次
// 运行写入的默认沙箱姿态（cli/config.go 的 config sandbox-defaults）共用本清单。
var PreinstalledCommandPackages = []string{"browser", "cua"}

// Options 是 cli 与 desktop 共享的唯一配置模型（配置参数就是一个结构体，
// vigo/flags AutoRegister/LoadCfg/DumpCfg 直接使用）：
//
//   - json tag：flag 名（-host/-key/-work_dir/-exec_timeout/-home_path）与 env 键
//     （HOST/KEY/WORK_DIR/EXEC_TIMEOUT/HOME_PATH）的来源，也是设置面（本包
//     SettingsUpdate，`aic config get|set`）的键
//   - yaml tag：配置文件的键（与 json tag 同名 snake_case）；未知字段忽略，错误授权字段阻止工具调用
//   - default tag：结构体默认值（无文件无 env 无 flag 时生效）
//   - desc tag：-h 帮助文案
//
// 落盘位置：$HOME/.aic/config.yaml（flags.DumpCfg，原子写；Path/StateDir/
// LogPath 同根，见 docs/architecture/overview.md 目录契约），
// cli 与 desktop 读写同一份——任一端的修改（编辑文件 / 页面绑定）另一端启动即生效。
//
// 解析优先级：显式 flag > 环境变量 > 配置文件（flags.LoadCfg）> default tag
// CommandConfig 是 host 普通进程或 MCP 命令的自包含执行定义。
// 技能 manifest 与设备 commands 配置共用这一数据形状；技能侧禁止 cwd/env/no_sandbox，
// 设备所有者手工定义则可以使用它们。
type CommandConfig struct {
	Run         []string          `json:"run,omitempty" yaml:"run"`
	URL         string            `json:"url,omitempty" yaml:"url"`
	Protocol    string            `json:"protocol,omitempty" yaml:"protocol"`
	IdleTimeout string            `json:"idle_timeout,omitempty" yaml:"idle_timeout"`
	Cwd         string            `json:"cwd,omitempty" yaml:"cwd"`
	Env         map[string]string `json:"env,omitempty" yaml:"env"`
	NoSandbox   bool              `json:"no_sandbox,omitempty" yaml:"no_sandbox"`
}

// CommandDefConfig 是命令定义级配置：应用配置（env）+ 沙箱策略（no_sandbox）。
//
// 一张表管两件事——它们都是「这条命令定义的运行配置」，不是一个管应用参数、
// 一个管提权策略。map key = 定义身份（skill:<skill_id>:<command_name> 或
// config:<alias>），不是可被同名替换的 alias：同名替换不继承配置。
//
// 写入面只有一个：commands config（设备侧命令）。配置文件里的同名段是
// 所有者直接改的等价物，热加载生效。
type CommandDefConfig struct {
	Env       map[string]string `json:"env,omitempty" yaml:"env"`
	NoSandbox bool              `json:"no_sandbox,omitempty" yaml:"no_sandbox"`
}

type Options struct {
	Commands      map[string]CommandConfig    `json:"commands,omitempty" yaml:"commands" desc:"registered process and MCP commands"`
	CommandConfig map[string]CommandDefConfig `json:"command_config,omitempty" yaml:"command_config" desc:"per-definition command configuration (env + sandbox policy), keyed by definition identity"`
	Host          string                      `json:"host" yaml:"host" default:"https://ivec-ai.com" desc:"platform address (NATS endpoint inferred)"`
	Key           string                      `json:"key" yaml:"key" desc:"device credential <host_id>.<vbase credential> (from platform device page)"`
	WorkDir       string                      `json:"work_dir" yaml:"work_dir" desc:"working directory for exec (default: ~/aic)"`
	IndexDisabled bool                        `json:"index_disabled" yaml:"index_disabled" desc:"disable the resident rg index (rg always walks live; default false)"`
	// IndexMaxBytes 是常驻索引摄入的内容语料字节上限（0 = 用内置默认 384MB）。
	//
	// 实测（pod 真实坐标系，/Users/veypi/ivec 语料 348.7MB）：
	//   预算  64MB → 索引堆  407MB，内容查询候选 19887（≈全量，无加速）
	//   预算 192MB → 索引堆 1068MB，内容查询候选 14198（≈全量，无加速）
	//   预算 384MB → 索引堆 2118MB，内容查询候选    93（完全加速）
	// 临界点是「预算覆盖全部语料」：预算不足时三元组只建了一部分，查询仍
	// 返回几乎全部候选 = 白建还吃内存。默认 384MB 刚好覆盖 348.7MB 语料。
	//
	// 注意索引堆约为语料的 6 倍——三元组集合 + 倒排表的放大。
	IndexMaxBytes int64 `json:"index_max_bytes" yaml:"index_max_bytes" default:"402653184" desc:"resident index content budget in bytes (0 = default 384MB; -1 = index file names only)"`
	// WalkIgnoreDirs 是目录遍历/索引的「自定义忽略目录」清单（规则 2）。
	// nil = 用库内缺省（node_modules/vendor/…，刻意不含 dist/build/
	// target/coverage——那些名字常是用户自己的业务目录）。
	WalkIgnoreDirs []string `json:"walk_ignore_dirs" yaml:"walk_ignore_dirs" desc:"directory names skipped by fs rg/ls and the resident index (empty = built-in defaults)"`
	// WalkMaxChildren 是规模限制的广度上限（规则 3）：目录直接子节点数
	// 超过它就停止递归与索引。0 = 用缺省 500。
	WalkMaxChildren int `json:"walk_max_children" yaml:"walk_max_children" default:"500" desc:"max direct children per directory (fs rg/ls + index); 0 = default 500"`
	// WalkMaxDepth 是规模限制的深度上限（规则 3）：0 = 用缺省 10。
	WalkMaxDepth int    `json:"walk_max_depth" yaml:"walk_max_depth" default:"10" desc:"max recursion depth (fs rg/ls + index); 0 = default 10"`
	ExecTimeout  string `json:"exec_timeout" yaml:"exec_timeout" default:"30m" desc:"exec background timeout"`
	// HomePath 默认打开地址（desktop 启动/托盘打开时加载 host+HomePath）：
	// 必须为 / 开头的路径（如 /、/a、/agents），默认 /。
	HomePath string `json:"home_path" yaml:"home_path" default:"/" desc:"default page path to open on platform (must start with /)"`
	// browser 技能包的 Chrome 路径/视口/状态目录通过 AIC_BROWSER_* env 配置。
	// NoSandbox 全局禁用 exec 进程沙箱（§5.10）：缺省 false = 沙箱开启；
	// 置 true 后所有 exec 调用跳过沙箱包装（与请求级 nosandbox 同效，无需审批）。
	// 慎用：等同放弃进程级隔离（仅建议本机可信环境）。
	NoSandbox bool `json:"no_sandbox" yaml:"no_sandbox" desc:"disable process sandbox for exec calls (default: sandbox enabled)"`
	// RTC 直连应答开关（WebRTC DataChannel，2026-09-10）：开启后 host 作为
	// 应答方接受 owner 页面发起的 RTC 直连（信令经 NATS，数据面 UDP/DTLS），
	// 能力摘要按 rtc/proxy 分别上报，凭据不进入摘要。
	// 关闭 RTC 仍保留服务器文件 proxy。
	RTC bool `json:"rtc" yaml:"rtc" default:"true" desc:"answer WebRTC direct links from owner pages (default true)"`

	// Zero values use the advertised device defaults (512 MiB / 64 MiB / 128).
	HostsUploadBytes      int64 `json:"hosts_upload_bytes,omitempty" yaml:"hosts_upload_bytes" desc:"maximum hosts upload size in bytes"`
	HostsProxyUploadBytes int64 `json:"hosts_proxy_upload_bytes,omitempty" yaml:"hosts_proxy_upload_bytes" desc:"maximum proxied hosts upload size in bytes"`
	HostsSources          int   `json:"hosts_sources,omitempty" yaml:"hosts_sources" desc:"maximum retained filesystem byte sources"`

	// Execution policies: deny first, then operation-covering allow, then default.
	ExecPolicy       string   `json:"exec_policy" yaml:"exec_policy" default:"open" desc:"registered command stance: deny | open"`
	ExecRules        []string `json:"exec_rules" yaml:"exec_rules" desc:"ordered allow:name / deny:name rules (first match wins)"`
	FsPolicy         string   `json:"fs_policy" yaml:"fs_policy" default:"deny" desc:"fs write stance: deny (writable via rules/roots only) | open (all writes except deny rules); reads are open except deny rules"`
	FsRules          []string `json:"fs_rules" yaml:"fs_rules" desc:"ordered fs rules: 'deny:|ro:|rw:' + path glob, first match wins; bare path covers its subtree; global patterns are rejected; permanent grants prepend here"`
	NetPolicy        string   `json:"net_policy" yaml:"net_policy" default:"open" desc:"sandboxed process outbound stance: open (default) | deny (localhost-only lockdown)"`
	NetRules         []string `json:"net_rules" yaml:"net_rules" desc:"ordered net rules: 'allow:|deny:' + host[:port], first match wins (builtin allow localhost:* stays last); permanent grants prepend here"`
	NetUpstreamProxy string   `json:"net_upstream_proxy" yaml:"net_upstream_proxy" desc:"explicit upstream proxy for the darwin deny-posture egress proxy (http:// or socks5://; never inherited from ambient env)"`
	SshPolicy        string   `json:"ssh_policy" yaml:"ssh_policy" default:"deny" desc:"ssh tool target stance: deny | open"`
	SshRules         []string `json:"ssh_rules" yaml:"ssh_rules" desc:"ordered ssh rules: 'allow:|deny:' + host[:port], first match wins; permanent grants prepend here"`
}

// Global 全局有效配置：NewOptions 初始化（默认值）→ flags.AutoRegister(Global)
// 叠加文件 < env < flag（flags.Parse 就地改写本实例，运行期只有这一份状态）；
// 设置面的写操作（settings.Update.Apply）落盘后由调用方重启进程生效。
var Global = NewOptions()

// NewOptions 返回带默认值的配置实例。
func NewOptions() *Options {
	o := &Options{}
	flags.SetDefaults(o)
	return o
}

// 授权策略取值（fs_policy/exec_policy/net_policy/ssh_policy 的合法值）。
const (
	PolicyDeny = "deny" // 仅 allow 放行
	PolicyOpen = "open" // 除 deny 全放
)

// NormalizePolicy 归一授权策略取值：空 → def（域默认）；非法值一律 deny（安全侧失败）。
func NormalizePolicy(s, def string) string {
	if s == PolicyOpen || s == PolicyDeny {
		return s
	}
	if s == "" {
		return def
	}
	return PolicyDeny
}

// Normalize repairs ordinary settings, but preserves malformed authorization
// values so they cannot silently become permissions or be erased by Save.
func (o *Options) Normalize() {
	h := strings.TrimSpace(o.Host)
	if h != "" && !strings.Contains(h, "://") {
		h = "https://" + h
	}
	u, err := url.Parse(h)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		o.Host = DefaultHost
	} else {
		o.Host = h
	}
	if d, err := time.ParseDuration(o.ExecTimeout); err != nil || d <= 0 {
		o.ExecTimeout = "30m"
	}
	o.HomePath = o.NormalizedHomePath()
	// 类型解析由 flags 完成；这里只处理设备权限规则的业务语义。
	for _, mode := range []struct {
		value    *string
		fallback string
	}{
		{&o.ExecPolicy, PolicyOpen}, {&o.FsPolicy, PolicyDeny},
		{&o.NetPolicy, PolicyOpen}, {&o.SshPolicy, PolicyDeny},
	} {
		if *mode.value == "" {
			*mode.value = mode.fallback
		}
	}
}

// ApplyConfigIssues prevents the generic parser's permissive fallback from
// enabling tools after an authorization field (or the entire file) failed to
// decode. Invalid markers must be explicitly replaced before saving; the file
// itself remains untouched and the local management API can still start.
func (o *Options) ApplyConfigIssues(issues []flags.ConfigIssue) {
	fields := map[string]any{
		"exec_policy": &o.ExecPolicy, "exec_rules": &o.ExecRules,
		"fs_policy": &o.FsPolicy, "fs_rules": &o.FsRules,
		"net_policy": &o.NetPolicy, "net_rules": &o.NetRules,
		"net_upstream_proxy": &o.NetUpstreamProxy,
		"ssh_policy":         &o.SshPolicy, "ssh_rules": &o.SshRules,
	}
	for _, issue := range issues {
		for name, field := range fields {
			if issue.Field != "" && issue.Field != name {
				continue
			}
			switch value := field.(type) {
			case *string:
				*value = "invalid"
			case *[]string:
				// A visible invalid entry survives the settings editor's trimming
				// of blank lines; unrelated form saves must not clear this error.
				*value = []string{"INVALID " + name + ": repair malformed configuration"}
			}
		}
	}
}

// NormalizedHomePath 返回规范化默认首页路径：空 → "/"；非 / 开头补 "/"；
// "//" 开头（协议相对 URL 形态，拼接后会被浏览器解析到别的站点）→ "/"。
func (o *Options) NormalizedHomePath() string {
	p := strings.TrimSpace(o.HomePath)
	if p == "" || strings.HasPrefix(p, "//") {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}

// HomeURL 返回默认打开地址 {host}{home_path}（host 可带产品壳路径前缀，
// 如 http://127.0.0.1:4000/rses/aiv + /a → http://127.0.0.1:4000/rses/aiv/a）。
func (o *Options) HomeURL() string {
	h := strings.TrimSpace(o.Host)
	if h == "" {
		h = DefaultHost
	}
	if !strings.Contains(h, "://") {
		h = "https://" + h
	}
	u, err := url.Parse(h)
	if err != nil || u.Host == "" {
		return h + o.NormalizedHomePath()
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + o.NormalizedHomePath()
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// Path 返回配置文件路径：$HOME/.aic/config.yaml。
func Path() (string, error) {
	dir, err := StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.yaml"), nil
}

// StateDir 返回设备状态根目录：$HOME/.aic（三平台统一，2026-10-01 目录两根
// 治理：弃 os.UserConfigDir 平台分叉根）。config.yaml / aic.log / state.json /
// browser / sessions / skills 等一切 pod 自持状态同根；对工具会话只读（不进
// 沙箱写白名单，config.yaml 另在 deny 表），仅 sessions/{sid} 按会话授写。
// 工具自身的持久状态（browser 数据目录等，不暴露给 AI）一律放这里，
// 禁止落用户工作区（workdir 可能是 git 仓库）。
func StateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".aic"), nil
}

// LogPath 返回日志文件路径：$HOME/.aic/aic.log（get_log 的数据源）。
func LogPath() (string, error) {
	dir, err := StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "aic.log"), nil
}

// LogWriter 返回日志文件 writer（console 格式无色，lumberjack 滚动 16MB×3）。
// cli 与 ConsoleWriter 双写；desktop 仅文件。
func LogWriter() (io.Writer, error) {
	p, err := LogPath()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	w := zerolog.NewConsoleWriter()
	w.Out = &lumberjack.Logger{Filename: p, MaxSize: 16, MaxBackups: 3, LocalTime: true}
	w.NoColor = true
	return w, nil
}

// LoadFile 仅读取配置文件返回独立副本，不触碰 Global——
// 设置面与 bind/unbind 子命令落盘用：基于文件配置修改，flag/env 启动覆盖不落盘。
// 配置文件不阻断启动和设置：普通字段错误回退默认值；授权字段错误或整体
// 损坏保留无效标记，阻止设备工具调用（fail-closed）。保存路径不以文件内容为门：
// 任何保存都落盘，坏内容的可见性由 INVALID 标记承担。废弃授权键（fs_deny 等）
// 直接失效（不做迁移），随下次重写自然清除。
func LoadFile() (*Options, error) {
	o := NewOptions()
	if p, err := Path(); err == nil {
		o.ApplyConfigIssues(flags.LoadCfg(p, o))
	}
	o.Normalize()
	return o, nil
}

// Save 持久化配置（yaml，flags.DumpCfg 原子写；含凭证，文件权限 0600）。
// 不以文件内容为门：任何保存都落盘——文件里已有什么只影响运行时工具门控，
// 不构成拒绝写入的理由；废弃键与未知键随重写自然消失。
func Save(o *Options) error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	o.Normalize()
	if err := flags.DumpCfg(p, o); err != nil {
		return err
	}
	// DumpCfg 以 0644 创建，凭证敏感改 0600
	return os.Chmod(p, 0o600)
}

// ValidateAuth rejects malformed authorization configuration before it becomes
// active. 原始值校验（不经 NormalizePolicy），非法 policy 不会被读点归一化吞掉。
func (o *Options) ValidateAuth() error {
	return AuthCfg{
		ExecPolicy: o.ExecPolicy, ExecRules: o.ExecRules,
		FsPolicy: o.FsPolicy, FsRules: o.FsRules,
		NetPolicy: o.NetPolicy, NetRules: o.NetRules, NetUpstreamProxy: o.NetUpstreamProxy,
		SshPolicy: o.SshPolicy, SshRules: o.SshRules,
	}.Validate()
}

// LockUpdate serializes local config read-modify-write transactions.
func LockUpdate() func() { configUpdateMu.Lock(); return configUpdateMu.Unlock }

var configUpdateMu sync.Mutex
