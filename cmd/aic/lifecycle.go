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
	"github.com/veypi/aic-pod/exec/host"
)

// 生命周期子命令：start / stop / restart / status / gui。
// 只管理执行层（pod）实例，与交互层正交：不碰桌面窗口内容，也不进 REPL。
// bare `aic`：交互式 TTY = REPL，非交互 = start（非前台）；前台运行必须显式
// -foreground，无托管不做后台化。

const (
	defaultSystemdUnit = "aic-pod.service"
	launchdLabel       = "ai.ivec.aic-pod"
)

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
func isPodComm(comm string) bool {
	name := strings.TrimSuffix(filepath.Base(strings.TrimSpace(comm)), ".exe")
	return name == "aic" || name == "aic-backend" || strings.HasPrefix(name, "aic-cli")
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

// cgroupUnit 返回当前进程所在的 systemd 服务单元名（经 pod exec 触发的场景）。
func cgroupUnit() string {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	for _, field := range strings.Split(string(b), "/") {
		field = strings.TrimSpace(field)
		if strings.HasSuffix(field, ".service") {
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
	if found && inst.Alive && inst.Verified {
		return fmt.Errorf("执行层已在运行（pid %d, host_id=%s）；要重启请用 aic restart", inst.State.PID, inst.State.HostID)
	}
	if found && inst.Alive && !inst.Verified {
		return fmt.Errorf("state.json 指向的 pid %d 存活但无法确认是 pod；请手动确认后再操作", inst.State.PID)
	}
	if o.Foreground {
		return runCmd()
	}
	svc := detectService()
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
	if svc := detectService(); svc != nil {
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
	if svc := detectService(); svc != nil {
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
	if svc := detectService(); svc != nil {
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
	if id := cfg.BoundHostID(cfg.Global.Key); id != "" {
		fmt.Printf("bound: yes (host_id=%s)\n", id)
	} else {
		fmt.Println("bound: no")
	}
	return nil
}

// runGUI 拉起/聚焦桌面窗口（同一安装的 GUI 前端，不是另一个客户端）。
func runGUI() error {
	switch runtime.GOOS {
	case "darwin":
		if _, err := os.Stat("/Applications/ivec.app"); err != nil {
			return guiNotInstalled()
		}
		_, err := runCommand("open", "-a", "ivec")
		return err
	case "windows":
		for _, p := range []string{
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "ivec", "ivec.exe"),
			filepath.Join(os.Getenv("ProgramFiles"), "ivec", "ivec.exe"),
		} {
			if _, err := os.Stat(p); err == nil {
				return startDetached(p)
			}
		}
		return guiNotInstalled()
	default:
		if p, err := exec.LookPath("ivec"); err == nil {
			return startDetached(p)
		}
		return guiNotInstalled()
	}
}

func guiNotInstalled() error {
	return errors.New("未检测到桌面版（ivec）；请先安装：https://github.com/veypi/aic-pod/releases/latest")
}

// startDetached 启动桌面应用后立即返回（不阻塞、不接管其日志）。
func startDetached(path string, args ...string) error {
	cmd := exec.Command(path, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
