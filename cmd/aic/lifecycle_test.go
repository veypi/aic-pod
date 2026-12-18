package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/exec/host"
)

func TestParseForegroundArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"-foreground"}, {"--foreground"}, {"-foreground=true"}} {
		fg, err := parseForegroundArgs(args)
		if err != nil {
			t.Fatalf("parseForegroundArgs(%v) = %v", args, err)
		}
		if fg != (len(args) > 0) {
			t.Fatalf("parseForegroundArgs(%v) = %v", args, fg)
		}
	}
	for _, bad := range [][]string{{"exec"}, {"desktop"}, {"-unknown"}, {"-foreground", "exec"}} {
		if _, err := parseForegroundArgs(bad); err == nil {
			t.Fatalf("parseForegroundArgs(%v) = nil, want error", bad)
		}
	}
}

func TestIsPodComm(t *testing.T) {
	for _, name := range []string{"aic", "/usr/local/bin/aic", "aic.exe", "aic-backend", "aic-cli-linux-arm64", "ivec ai", "/Applications/ivec ai.app/Contents/MacOS/ivec ai", "ivec ai.exe"} {
		if !isPodComm(name) {
			t.Fatalf("isPodComm(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"bash", "not-aic", "aicli", "sleep", "", "ivec"} {
		if isPodComm(name) {
			t.Fatalf("isPodComm(%q) = true, want false", name)
		}
	}
}

// stubProcs 注入进程原语：真实 ps / signal 在沙箱里不可用，测试必须可判定。
func stubProcs(t *testing.T, alive bool, comm string, commOK bool) *[]int {
	t.Helper()
	oldAlive, oldComm, oldStop := processAlive, processComm, stopProcess
	stopped := &[]int{}
	processAlive = func(pid int) bool { return alive }
	processComm = func(pid int) (string, bool) { return comm, commOK }
	stopProcess = func(pid int) error {
		*stopped = append(*stopped, pid)
		return nil
	}
	t.Cleanup(func() { processAlive, processComm, stopProcess = oldAlive, oldComm, oldStop })
	return stopped
}

func writeStateFile(t *testing.T, st host.State) {
	t.Helper()
	isolateConfigDir(t)
	dir, err := cfg.StateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// stubGUI 注入界面分支：guiWanted 决定走不走界面，guiRun 只记调用（不开窗），
// guiForward 模拟单实例转发（forwarded=false = 锁不可用 / 没有实例）。
func stubGUI(t *testing.T, wanted, forwarded bool) (runCalls *int, forwardCalls *int) {
	t.Helper()
	oldWanted, oldRun, oldForward := guiWanted, guiRun, guiForward
	run, forward := 0, 0
	guiWanted = func() bool { return wanted }
	guiRun = func() error { run++; return nil }
	guiForward = func() bool { forward++; return forwarded }
	t.Cleanup(func() { guiWanted, guiRun, guiForward = oldWanted, oldRun, oldForward })
	return &run, &forward
}

// TestAicUnitFromCgroup：cgroup 里不是 aic 前缀的 unit（CI runner 的
// hosted-compute-agent.service、cron.service 等）不得被当成托管 unit。
func TestAicUnitFromCgroup(t *testing.T) {
	if got := aicUnitFromCgroup("0::/system.slice/hosted-compute-agent.service\n"); got != "" {
		t.Fatalf("foreign unit = %q, want empty", got)
	}
	if got := aicUnitFromCgroup("0::/system.slice/aic-pod.service\n"); got != "aic-pod.service" {
		t.Fatalf("aic unit = %q", got)
	}
	if got := aicUnitFromCgroup("0::/system.slice/aic-host.service/sub.slice\n"); got != "aic-host.service" {
		t.Fatalf("aic custom unit = %q", got)
	}
}

// stubUnmanaged 注入「未托管」：测试机自己可能跑在别的 systemd unit 下
// （GitHub runner 的 cgroup 就是 hosted-compute-agent.service），不能靠环境判托管。
func stubUnmanaged(t *testing.T) {
	t.Helper()
	old := detectServiceFn
	detectServiceFn = func() *service { return nil }
	t.Cleanup(func() { detectServiceFn = old })
}

// TestStartPicksGUIByEnvironment：aic start 按环境决定带不带界面。
func TestStartPicksGUIByEnvironment(t *testing.T) {
	stubProcs(t, true, "", false)
	stubUnmanaged(t)
	// 无实例 + 桌面终端 → 起界面（执行层 + 窗口同进程）
	runCalls, _ := stubGUI(t, true, true)
	isolateConfigDir(t)
	if err := runStart(lifecycleOptions{}, nil); err != nil {
		t.Fatalf("runStart gui = %v, want nil", err)
	}
	if *runCalls != 1 {
		t.Fatalf("guiRun calls = %d, want 1", *runCalls)
	}
	// 无实例 + 非桌面终端 / 非交互 → 不起界面，走托管路径（未托管即报错）
	stubGUI(t, false, false)
	if err := runStart(lifecycleOptions{}, nil); err == nil || !strings.Contains(err.Error(), "未托管") {
		t.Fatalf("runStart headless = %v, want 未托管报错", err)
	}
	// 已有界面实例 + 桌面终端 → 只转发（唤起窗口），不起第二个
	_, forwardCalls := stubGUI(t, true, true)
	writeStateFile(t, host.State{PID: 1234, Exe: "/usr/local/bin/aic", UI: true})
	if err := runStart(lifecycleOptions{}, nil); err != nil {
		t.Fatalf("runStart with live gui = %v, want nil", err)
	}
	if *forwardCalls != 1 {
		t.Fatalf("guiForward calls = %d, want 1", *forwardCalls)
	}
	// 转发不可用（锁退化 / 对方刚退出）→ 仍按「已在运行」拒绝，不抢
	stubGUI(t, true, false)
	if err := runStart(lifecycleOptions{}, nil); err == nil || !strings.Contains(err.Error(), "已在运行") {
		t.Fatalf("runStart without forward = %v, want 已在运行", err)
	}
	// 已有无界面实例 → 拒绝（不抢）
	stubGUI(t, true, true)
	writeStateFile(t, host.State{PID: 1234, Exe: "/usr/local/bin/aic"})
	if err := runStart(lifecycleOptions{}, nil); err == nil || !strings.Contains(err.Error(), "已在运行") {
		t.Fatalf("runStart with headless instance = %v, want 已在运行", err)
	}
	// -foreground 是自动化锚点：永不起界面、不转发，已有实例一律拒绝
	writeStateFile(t, host.State{PID: 1234, Exe: "/usr/local/bin/aic", UI: true})
	if err := runStart(lifecycleOptions{Foreground: true}, nil); err == nil || !strings.Contains(err.Error(), "已在运行") {
		t.Fatalf("runStart -foreground = %v, want 已在运行", err)
	}
}

// TestRestartRefusesGUIInstance：restart 不把带窗口的进程换成无界面进程。
func TestRestartRefusesGUIInstance(t *testing.T) {
	stubProcs(t, true, "", false)
	stubUnmanaged(t)
	stubGUI(t, true, true)
	isolateConfigDir(t)
	writeStateFile(t, host.State{PID: 1234, Exe: "/usr/local/bin/aic", UI: true})
	if err := runRestart(lifecycleOptions{Foreground: true}, []string{"-foreground"}); err == nil || !strings.Contains(err.Error(), "桌面界面持有") {
		t.Fatalf("runRestart on gui instance = %v, want 桌面界面持有", err)
	}
}

func TestRunningInstanceVerification(t *testing.T) {
	isolateConfigDir(t)
	if _, found := runningInstance(); found {
		t.Fatal("no state.json must mean not found")
	}
	// 新版 state.json 带 exe → 不依赖 ps
	stubProcs(t, true, "", false)
	writeStateFile(t, host.State{PID: 1234, Exe: "/usr/local/bin/aic"})
	inst, found := runningInstance()
	if !found || !inst.Alive || !inst.Verified {
		t.Fatalf("exe-based verification failed: %+v found=%v", inst, found)
	}
	// exe 不是 pod → 不核实
	writeStateFile(t, host.State{PID: 1234, Exe: "/bin/sleep"})
	inst, _ = runningInstance()
	if !inst.Alive || inst.Verified {
		t.Fatalf("non-pod exe must be unverified: %+v", inst)
	}
	// 旧版无 exe → 回退 comm 核验
	stubProcs(t, true, "aic-cli-linux-arm64", true)
	writeStateFile(t, host.State{PID: 1234})
	inst, _ = runningInstance()
	if !inst.Verified {
		t.Fatalf("comm fallback should verify: %+v", inst)
	}
	// 旧版无 exe 且 ps 不可用（沙箱）→ 不核实
	stubProcs(t, true, "", false)
	inst, _ = runningInstance()
	if !inst.Alive || inst.Verified {
		t.Fatalf("unavailable ps must leave unverified: %+v", inst)
	}
	// 进程已死 → Alive=false
	stubProcs(t, false, "", false)
	writeStateFile(t, host.State{PID: 1234, Exe: "/usr/local/bin/aic"})
	inst, _ = runningInstance()
	if inst.Alive {
		t.Fatal("dead pid must not be alive")
	}
}

func TestStartRefusesLiveInstances(t *testing.T) {
	stubProcs(t, true, "", false)
	writeStateFile(t, host.State{PID: 1234, Exe: "/usr/local/bin/aic", HostID: "h1"})
	if err := runStart(lifecycleOptions{}, nil); err == nil || !strings.Contains(err.Error(), "已在运行") {
		t.Fatalf("runStart = %v, want 拒绝已在运行", err)
	}
	// 存活但身份未核实 → 同样拒绝（不猜、不抢）
	writeStateFile(t, host.State{PID: 1234})
	if err := runStart(lifecycleOptions{}, nil); err == nil || !strings.Contains(err.Error(), "无法确认") {
		t.Fatalf("runStart unverified = %v, want 拒绝", err)
	}
	// `start -foreground` 必须先解析成功（再被互斥拒绝），不能报 unknown argument。
	writeStateFile(t, host.State{PID: 1234, Exe: "/usr/local/bin/aic", HostID: "h1"})
	if err := runStart(lifecycleOptions{}, []string{"-foreground"}); err == nil || !strings.Contains(err.Error(), "已在运行") {
		t.Fatalf("runStart -foreground = %v, want 解析通过后被互斥拒绝", err)
	}
}

func TestRunStartUnmanaged(t *testing.T) {
	stubProcs(t, false, "", false)
	stubUnmanaged(t)
	isolateConfigDir(t)
	// 无存活实例 + 无托管 + 非前台 → 明确报错（不后台化、不静默前台阻塞）
	if err := runStart(lifecycleOptions{}, nil); err == nil || !strings.Contains(err.Error(), "未托管") {
		t.Fatalf("runStart unmanaged = %v, want 未托管报错", err)
	}
	// restart 无托管且不带 -foreground → 报错
	if err := runRestart(lifecycleOptions{}, nil); err == nil || !strings.Contains(err.Error(), "-foreground") {
		t.Fatalf("runRestart unmanaged = %v, want 提示 -foreground", err)
	}
	// stop 无实例 → 明确报错
	if err := runStop(nil); err == nil || !strings.Contains(err.Error(), "未在运行") {
		t.Fatalf("runStop without instance = %v, want 未在运行", err)
	}
}

func TestStopRequiresVerifiedProcess(t *testing.T) {
	stopped := stubProcs(t, true, "", false)
	stubUnmanaged(t)
	// 未核实 → 拒绝发信号
	writeStateFile(t, host.State{PID: 1234})
	if err := runStop(nil); err == nil || !strings.Contains(err.Error(), "无法确认") {
		t.Fatalf("runStop unverified = %v", err)
	}
	if len(*stopped) != 0 {
		t.Fatalf("unverified pid must not be signaled: %v", *stopped)
	}
	// 核实 → 发 SIGTERM
	writeStateFile(t, host.State{PID: 1234, Exe: "/usr/local/bin/aic"})
	if err := runStop(nil); err != nil {
		t.Fatal(err)
	}
	if len(*stopped) != 1 || (*stopped)[0] != 1234 {
		t.Fatalf("stopped = %v, want [1234]", *stopped)
	}
	// 未运行 → 明确报错
	stubProcs(t, false, "", false)
	if err := runStop(nil); err == nil || !strings.Contains(err.Error(), "未在运行") {
		t.Fatalf("runStop dead = %v", err)
	}
}

func TestServiceCommands(t *testing.T) {
	var calls []string
	fakeRun := func(args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		return "loaded", nil
	}
	sys := &service{kind: "systemd", unit: "aic-pod.service", run: fakeRun}
	if err := sys.start(); err != nil {
		t.Fatal(err)
	}
	if err := sys.stop(); err != nil {
		t.Fatal(err)
	}
	if err := sys.restart(); err != nil {
		t.Fatal(err)
	}
	ld := &service{kind: "launchd", unit: launchdLabel, run: fakeRun}
	if err := ld.start(); err != nil {
		t.Fatal(err)
	}
	if err := ld.stop(); err != nil {
		t.Fatal(err)
	}
	if err := ld.restart(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"systemctl start aic-pod.service",
		"systemctl stop aic-pod.service",
		"systemctl restart aic-pod.service",
		"launchctl bootstrap gui/" + strconv.Itoa(os.Getuid()) + " " + launchdPlistPath(),
		"launchctl bootout " + launchdTarget(),
		"launchctl kickstart -k " + launchdTarget(),
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("calls[%d] = %q, want %q", i, calls[i], want[i])
		}
	}
}

func TestDetectServiceLaunchd(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("launchd only")
	}
	isolateConfigDir(t)
	if svc := detectService(); svc != nil {
		t.Fatalf("no plist must mean unmanaged, got %+v", svc)
	}
	if err := os.MkdirAll(filepath.Dir(launchdPlistPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launchdPlistPath(), []byte("<plist/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := detectService()
	if svc == nil || svc.kind != "launchd" || svc.unit != launchdLabel {
		t.Fatalf("detectService() = %+v, want launchd %s", svc, launchdLabel)
	}
}

// TestStatusNeverLeaksKey：status 只显示 host_id，不打印凭证本体。
func TestStatusNeverLeaksKey(t *testing.T) {
	isolateConfigDir(t)
	old := cfg.Global.Key
	cfg.Global.Key = "abcdef.0011.2233.4455"
	t.Cleanup(func() { cfg.Global.Key = old })
	out := capture(t, func() error { return runStatus() })
	for _, want := range []string{"version:", "running:", "managed:", "host:", "work_dir:", "bound: yes (host_id=abcdef)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "0011.2233.4455") {
		t.Fatalf("status leaked credential:\n%s", out)
	}
}
