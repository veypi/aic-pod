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

func TestIsPodComm(t *testing.T) {	for _, name := range []string{"aic", "/usr/local/bin/aic", "aic.exe", "aic-backend", "aic-cli-linux-arm64"} {
		if !isPodComm(name) {
			t.Fatalf("isPodComm(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"bash", "not-aic", "aicli", "sleep", ""} {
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
