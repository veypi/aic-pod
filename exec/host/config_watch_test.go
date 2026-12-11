package host

import (
	"testing"
	"time"

	"github.com/veypi/aic-pod/core/cfg"
)

// 坏配置的重试必须退避：2026-11-29 实测 pod 每 2 秒重试一次配置重载
// （manifest 字段不兼容），累计 35806 次全量重建命令表，CPU 与内存被拖垮。
// 退避到上限后，同一份坏配置不再反复消耗资源。
func TestConfigReloadGateBacksOffOnRepeatedFailure(t *testing.T) {
	gate := &configReloadGate{}
	now := time.Now()
	const fingerprint = "broken"

	if !gate.shouldTry(fingerprint, now) {
		t.Fatal("first attempt on a new fingerprint must proceed")
	}
	// 首次失败后：退避间隔至少为基础间隔。
	gate.fail(fingerprint, now)
	if gate.retryDelay < commandConfigRetryInterval {
		t.Fatalf("retry delay = %v, want >= %v", gate.retryDelay, commandConfigRetryInterval)
	}
	// 退避窗口内不再重试。
	if gate.shouldTry(fingerprint, now.Add(time.Second)) {
		t.Fatal("retry happened inside the backoff window")
	}
	// 连续失败 → 间隔指数增长并封顶。
	previous := gate.retryDelay
	for i := 0; i < 20; i++ {
		now = now.Add(time.Hour)
		if !gate.shouldTry(fingerprint, now) {
			t.Fatalf("attempt %d was skipped outside the backoff window", i)
		}
		gate.fail(fingerprint, now)
		if gate.retryDelay < previous {
			t.Fatalf("retry delay shrank: %v -> %v", previous, gate.retryDelay)
		}
		if gate.retryDelay > commandConfigMaxRetry {
			t.Fatalf("retry delay = %v, want <= %v", gate.retryDelay, commandConfigMaxRetry)
		}
		previous = gate.retryDelay
	}
	// 成功一次后重置：同一指纹立即可再试。
	gate.applied(fingerprint)
	if gate.retryDelay != 0 {
		t.Fatalf("retry delay after success = %v, want 0", gate.retryDelay)
	}
}

// 配置指纹变化（内容真的改了）必须立即重试，不受退避影响。
func TestConfigReloadGateRetriesImmediatelyOnNewFingerprint(t *testing.T) {
	gate := &configReloadGate{}
	now := time.Now()
	gate.shouldTry("broken-a", now)
	gate.fail("broken-a", now)
	if !gate.shouldTry("broken-b", now.Add(time.Second)) {
		t.Fatal("a changed fingerprint must be retried immediately")
	}
}

// 配置热加载统一走 commands/command_config；运行期未落盘命令不受文件重载影响。
func TestReloadCommandConfigRegistersReplacesAndRemoves(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c, _ := testClient(t)
	first := cfg.CommandConfig{Run: []string{"/bin/echo"}, Protocol: "mcp"}
	if err := cfg.Save(&cfg.Options{Commands: map[string]cfg.CommandConfig{"fixture": first}}); err != nil {
		t.Fatal(err)
	}
	if err := c.reloadCommandConfig(); err != nil {
		t.Fatalf("reload add: %v", err)
	}
	if !c.cmds.has("fixture") {
		t.Fatal("configured MCP service was not registered as a vsh command")
	}
	c.cmds.mu.RLock()
	oldManager := c.cmds.managers["fixture"]
	c.cmds.mu.RUnlock()

	// 姿态变化 = 定义变化：只替换该命令的 manager。
	second := first
	second.NoSandbox = true
	if err := cfg.Save(&cfg.Options{Commands: map[string]cfg.CommandConfig{"fixture": second}}); err != nil {
		t.Fatal(err)
	}
	if err := c.reloadCommandConfig(); err != nil {
		t.Fatalf("reload replace: %v", err)
	}
	c.cmds.mu.RLock()
	newManager := c.cmds.managers["fixture"]
	def := c.cmds.active["fixture"]
	c.cmds.mu.RUnlock()
	if newManager == oldManager || !def.noSandbox() {
		t.Fatal("command posture change did not land")
	}

	if err := cfg.Save(&cfg.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := c.reloadCommandConfig(); err != nil {
		t.Fatalf("reload remove: %v", err)
	}
	if c.cmds.has("fixture") {
		t.Fatal("removed configured command is still registered")
	}
}

func TestReloadCommandConfigPreservesRuntimeCommands(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c, _ := testClient(t)
	def := &hostCommand{
		ID: "config:runtime", Alias: "runtime", Source: commandSourceConfig,
		Config: cfg.CommandConfig{URL: "https://example.test/mcp", Protocol: "mcp"},
	}
	if err := c.cmds.upsertRuntime(def); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(&cfg.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := c.reloadCommandConfig(); err != nil {
		t.Fatal(err)
	}
	if !c.cmds.has("runtime") {
		t.Fatal("file reload removed a process-level runtime command")
	}
}
