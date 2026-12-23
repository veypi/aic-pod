package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/creds"
	"github.com/veypi/aic-pod/exec/host"
)

// 生命周期子命令：start / stop / restart / status。
// 管的是执行层（pod）实例：start 按环境决定带不带界面，其余只做生命周期。
// bare `aic`：交互式 TTY = 内联 Agent TUI，非交互 = start（非前台）；无界面前台运行必须显式
// -foreground（自动化 / 服务管理器专用），无托管不做后台化。

const (
	defaultSystemdUnit = "aic-pod.service"
	launchdLabel       = "ai.ivec.aic-pod"
)

// errInstanceRunning：执行层已有存活实例（互斥）。界面形态据此给出「怎么接管」的提示。
var errInstanceRunning = errors.New("执行层已在运行")

// lifecycleOptions 是 start / restart 的参数。
type lifecycleOptions struct {
	Foreground bool `json:"foreground" desc:"run in the foreground (required when unmanaged)"`
}

// runCommand 是外部命令出口（测试可注入）。输出 = CombinedOutput。
var runCommand = func(args ...string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("empty command")
	}
	out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// parseForegroundArgs 解析 start / restart 的参数：只有 -foreground（可前可后）。
// Go 的 flag 包遇到第一个非 flag 参数就停止解析，所以两种顺序都要接受。
func parseForegroundArgs(args []string) (bool, error) {
	foreground := false
	for _, a := range args {
		switch a {
		case "-foreground", "--foreground", "-foreground=true":
			foreground = true
		default:
			return false, fmt.Errorf("unknown argument %q（只支持 -foreground）", a)
		}
	}
	return foreground, nil
}

// guiWanted 可注入（测试）：从 Finder 启动的 .app，或人在终端敲
// aic start（stdin 与 stdout 都是终端、不带 -foreground），才起界面；
// 管道 / CI / 服务管理器 / 无桌面会话走无界面路径。
// guiAvailable / guiRun / guiForward 由 build tag 提供：aic_desktop 走 gui 包，
// CLI 构建（无 tag）恒为不可用（见 desktop_ui.go / desktop_cli.go）。
var guiWanted = func() bool {
	return launchedAsApp() || (isTerminal(os.Stdin) && isTerminal(os.Stdout) && guiAvailable())
}

// ---- 执行层实例发现（state.json + 进程校验） ----

// instanceState 是 state.json 与进程核验的合成结果。
type instanceState struct {
	State    host.State
	Alive    bool // pid 存活
	Verified bool // 可执行名已核实为 pod
}

// runningInstance 核验执行层实例：Alive = pid 存活；Verified = 可执行名确属 pod。
// 新版 state.json 带 exe（写入进程自己的 os.Executable），无需外部命令；
// 旧版没有 exe 才退回进程 comm 核验（沙箱里 ps 可能被拒 → Verified=false，
// 宁可拒绝发信号也不误杀）。
func runningInstance() (instanceState, bool) {
	st, ok := host.ReadState()
	if !ok || st.PID <= 0 {
		return instanceState{}, false
	}
	inst := instanceState{State: st, Alive: processAlive(st.PID)}
	if st.Exe != "" {
		inst.Verified = isPodComm(st.Exe)
	} else if comm, ok := processComm(st.PID); ok {
		inst.Verified = isPodComm(comm)
	}
	return inst, true
}

// isPodComm 只认 pod 自身可执行名，防止 state.json 里的陈旧 pid 误伤无关进程。
// 「ivec ai」是 mygo 打包出的 .app 内可执行文件（mygo.json 的 name）。
func isPodComm(comm string) bool {
	name := strings.TrimSuffix(filepath.Base(strings.TrimSpace(comm)), ".exe")
	return name == "aic" || name == "aic-backend" || strings.HasPrefix(name, "aic-cli") || name == "ivec ai"
}

// ---- 托管形态 ----

// service 是执行层的托管形态（systemd / launchd）。run 可注入（测试）。
type service struct {
	kind string // systemd | launchd
	unit string
	run  func(args ...string) (string, error)
}

func launchdPlistPath() string {
	return filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents", launchdLabel+".plist")
}

func launchdTarget() string {
	return fmt.Sprintf("gui/%d/%s", os.Getuid(), launchdLabel)
}

// detectService 探测执行层托管形态；未托管（或无服务管理器）返回 nil。
func detectService() *service {
	switch runtime.GOOS {
	case "linux":
		if _, err := exec.LookPath("systemctl"); err != nil {
			return nil
		}
		unit := strings.TrimSpace(os.Getenv("AIC_UNIT"))
		if unit == "" {
			unit = cgroupUnit()
		}
		if unit == "" {
			unit = defaultSystemdUnit
		}
		s := &service{kind: "systemd", unit: unit, run: runCommand}
		// 容器/无 systemd 环境 show 会失败 → 视为未托管，不报错。
		out, err := s.run("systemctl", "show", unit, "-p", "LoadState", "--value")
		if err != nil || strings.TrimSpace(out) != "loaded" {
			return nil
		}
		return s
	case "darwin":
		if _, err := os.Stat(launchdPlistPath()); err != nil {
			return nil
		}
		return &service{kind: "launchd", unit: launchdLabel, run: runCommand}
	default:
		return nil
	}
}

// detectServiceFn 可注入（测试）：Cmd 生命周期测试不依赖宿主机真实存在的
// systemd / launchd 环境（CI runner 自己就跑在某个 systemd unit 里）。
var detectServiceFn = detectService

// cgroupUnit 返回当前进程所在的 systemd 服务单元名（经 pod exec 触发的场景）。
// 只认 aic 前缀的 unit：进程可能跑在任何其他 systemd 服务里（CI runner、cron、
// 别的守护进程），那些 unit 不是我们的，拿来 stop/restart 会误伤无关服务。
func cgroupUnit() string {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	return aicUnitFromCgroup(string(b))
}

// aicUnitFromCgroup 从 /proc/self/cgroup 文本里挑出属于我们的 unit（aic 前缀）。
func aicUnitFromCgroup(content string) string {
	for _, field := range strings.Split(content, "/") {
		field = strings.TrimSpace(field)
		if strings.HasSuffix(field, ".service") && strings.HasPrefix(field, "aic") {
			return field
		}
	}
	return ""
}

func (s *service) start() error {
	if s.kind == "launchd" {
		_, err := s.run("launchctl", "bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), launchdPlistPath())
		return err
	}
	_, err := s.run("systemctl", "start", s.unit)
	return err
}

func (s *service) stop() error {
	if s.kind == "launchd" {
		_, err := s.run("launchctl", "bootout", launchdTarget())
		return err
	}
	_, err := s.run("systemctl", "stop", s.unit)
	return err
}

func (s *service) restart() error {
	if s.kind == "launchd" {
		_, err := s.run("launchctl", "kickstart", "-k", launchdTarget())
		return err
	}
	_, err := s.run("systemctl", "restart", s.unit)
	return err
}

// status 返回一行状态描述（active / enabled / pid）。
func (s *service) status() string {
	if s.kind == "launchd" {
		out, err := s.run("launchctl", "print", launchdTarget())
		if err != nil {
			return "not loaded"
		}
		for _, line := range strings.Split(out, "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "state = "); ok {
				return strings.TrimSpace(v)
			}
		}
		return "loaded"
	}
	out, err := s.run("systemctl", "show", s.unit, "-p", "ActiveState,SubState,UnitFileState,MainPID", "--value")
	if err != nil {
		return "unknown"
	}
	parts := strings.Fields(out)
	return strings.Join(parts, " ")
}

// warnSelfManaged 当前进程由目标 unit 托管时（经 pod exec 触发）先警告：
// 停止/重启会连带终止本次调用并断开平台通道。
func warnSelfManaged(svc *service) {
	if svc.kind == "systemd" && cgroupUnit() == svc.unit {
		fmt.Fprintf(os.Stderr, "warning: 当前进程由 %s 托管；stop/restart 会连带终止本次调用并断开平台通道\n", svc.unit)
	}
}

// ---- 子命令 ----

func runStart(o lifecycleOptions, args []string) error {
	fg, err := parseForegroundArgs(args)
	if err != nil {
		return err
	}
	o.Foreground = o.Foreground || fg
	inst, found := runningInstance()
	if found && inst.Alive {
		if !inst.Verified {
			return fmt.Errorf("state.json 指向的 pid %d 存活但无法确认是 pod；请手动确认后再操作", inst.State.PID)
		}
		// 已有界面实例 + 人在桌面敲 aic start：只转发（唤起窗口），绝不启动第二个。
		if inst.State.UI && !o.Foreground && guiWanted() && guiForward() {
			return nil
		}
		return fmt.Errorf("%w（pid %d, host_id=%s）；要重启请用 aic restart", errInstanceRunning, inst.State.PID, inst.State.HostID)
	}
	if o.Foreground {
		return runCmd()
	}
	if guiWanted() {
		return guiRun()
	}
	svc := detectServiceFn()
	if svc == nil {
		return errors.New("未托管服务：前台运行用 aic start -foreground；托管部署用 install.sh（Linux AIC_SERVICE=1 / macOS launchd）")
	}
	if err := svc.start(); err != nil {
		return err
	}
	fmt.Printf("执行层已启动：%s %s\n", svc.kind, svc.unit)
	return nil
}

func runStop(args []string) error {
	if _, err := parseForegroundArgs(args); err != nil {
		return err
	}
	if svc := detectServiceFn(); svc != nil {
		warnSelfManaged(svc)
		if err := svc.stop(); err != nil {
			return err
		}
		fmt.Printf("执行层已停止：%s %s\n", svc.kind, svc.unit)
		return nil
	}
	st, ok := runningInstance()
	if !ok || !st.Alive {
		return errors.New("执行层未在运行")
	}
	if !st.Verified {
		return fmt.Errorf("无法确认 pid %d 是 pod 进程，已拒绝发信号；请手动确认", st.State.PID)
	}
	if err := stopProcess(st.State.PID); err != nil {
		return err
	}
	fmt.Printf("已停止执行层进程 pid=%d\n", st.State.PID)
	return nil
}

func runRestart(o lifecycleOptions, args []string) error {
	fg, err := parseForegroundArgs(args)
	if err != nil {
		return err
	}
	o.Foreground = o.Foreground || fg
	if svc := detectServiceFn(); svc != nil {
		warnSelfManaged(svc)
		if err := svc.restart(); err != nil {
			return err
		}
		fmt.Printf("执行层已重启：%s %s\n", svc.kind, svc.unit)
		return nil
	}
	if !o.Foreground {
		return errors.New("未托管服务：restart 需要 -foreground（先停旧进程，再在前台跑新的）")
	}
	if st, ok := runningInstance(); ok && st.Alive {
		if !st.Verified {
			return fmt.Errorf("无法确认 pid %d 是 pod 进程，已拒绝发信号；请手动确认", st.State.PID)
		}
		if st.State.UI {
			return fmt.Errorf("执行层由桌面界面持有（pid %d）；请在应用内退出或 aic stop 后重试", st.State.PID)
		}
		if err := stopProcess(st.State.PID); err != nil {
			return err
		}
	}
	return runCmd()
}

// runStatus 打印执行层状态（纯文本 key: value；不打印凭证本体）。
func runStatus() error {
	st, hasState := host.ReadState()
	inst, found := runningInstance()
	fmt.Printf("version: %s\n", cfg.Version)
	if found && inst.Alive {
		if inst.Verified {
			fmt.Printf("running: yes (pid %d)\n", inst.State.PID)
		} else {
			fmt.Printf("running: unknown (pid %d 存活但身份未核实)\n", inst.State.PID)
		}
	} else {
		fmt.Println("running: no")
	}
	fmt.Printf("ui: %t\n", found && inst.Alive && inst.State.UI)
	if svc := detectServiceFn(); svc != nil {
		fmt.Printf("managed: %s %s (%s)\n", svc.kind, svc.unit, svc.status())
	} else {
		fmt.Println("managed: unmanaged")
	}
	if hasState {
		fmt.Printf("connected: %t (host_id=%s, updated_at=%s)\n", st.Connected, st.HostID, st.UpdatedAt)
		if st.LastError != "" {
			fmt.Printf("last_error: %s\n", st.LastError)
		}
	} else {
		fmt.Println("connected: unknown（无 state.json）")
	}
	fmt.Printf("host: %s\n", cfg.Global.Host)
	fmt.Printf("work_dir: %s\n", cfg.Global.WorkDir)
	if id := cfg.BoundHostID(creds.Current()); id != "" {
		fmt.Printf("bound: yes (host_id=%s)\n", id)
	} else {
		fmt.Println("bound: no")
	}
	return nil
}
