package host

import (
	"bufio"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

func TestBridgeSuffixAndOwnerValidation(t *testing.T) {
	const selfHost = "0123456789abcdef0123456789abcdef0001"
	validSubs := []string{
		"s.*", "s.*.stream", "s.abc123.stream", "s.abc_1-2", "aigc.*", "aigc.jobs", "aigc.job.job_1",
		"hdn." + selfHost + ".rtc.in",
	}
	for _, s := range validSubs {
		if !validBridgeSubSuffix(s, selfHost) {
			t.Fatalf("valid subscription suffix rejected: %q", s)
		}
	}
	invalidSubs := []string{
		"", " s.*", "s.* ", ".s", "s.", "s..x", "a b", ">", "s.>", "s.a*b", "s.a>b", "aigc.a.>.b",
		"hdn.other.rtc.in", "hdn.*.rtc.in", "hdn.123456789012345678901234567890123456.rtc.in",
		"hdn." + selfHost + ".tools.req", // 禁止网页截走 host 工具请求
		"hup.caps", "foo.hup.presence", "$SYS.REQ", "s.a;b", "c.abc",
	}
	for _, s := range invalidSubs {
		if validBridgeSubSuffix(s, selfHost) {
			t.Fatalf("unsafe or disallowed subscription suffix accepted: %q", s)
		}
	}

	validPubs := []string{"hdn." + selfHost + ".rtc.in", "hdn.other-host_1.rtc.in"}
	for _, s := range validPubs {
		if !validBridgePubSuffix(s) {
			t.Fatalf("valid publish suffix rejected: %q", s)
		}
	}
	invalidPubs := []string{"", "hdn.x.*.rtc.in", "hdn.*.rtc.in", "hdn.x.rtc", "hdn.x.y.rtc.in", "s.abc", "aigc.jobs", "hup." + selfHost + ".caps"}
	for _, s := range invalidPubs {
		if validBridgePubSuffix(s) {
			t.Fatalf("disallowed publish suffix accepted: %q", s)
		}
	}
}

func TestBridgeChannelOwnerLifecycleAndValidation(t *testing.T) {
	c := &Client{uid: "u1", hostID: "h1"}
	if err := c.BridgeSub("s1", "s.*", ""); err == nil {
		t.Fatal("empty owner must be rejected")
	}
	if err := c.BridgeSub("s1", "s.*", "gen1"); err == nil {
		t.Fatal("BridgeSub on disconnected host must fail")
	}
	st := c.BridgeStatus()
	if st["connected"] != false || st["host_id"] != "h1" {
		t.Fatalf("BridgeStatus = %v", st)
	}

	// 旧 owner 退订不影响新 owner 订阅；当前 owner 退订幂等清理。
	c.bridgeOwner = "gen2"
	c.bridgeSubs = map[string]bridgeSubEntry{"s1": {suffix: "s.*"}}
	c.BridgeUnsub("s1", "gen1")
	if len(c.bridgeSubs) != 1 {
		t.Fatal("stale generation BridgeUnsub must not remove current generation subscription")
	}
	c.BridgeUnsub("s1", "gen2")
	if len(c.bridgeSubs) != 0 {
		t.Fatal("BridgeUnsub must delete map entry even when handle nil")
	}

	if err := c.BridgePub("s.abc", []byte("x")); err == nil || err.Error() != "invalid host bridge publish suffix" {
		t.Fatalf("BridgePub must reject non-rtc suffix before publish, got %v", err)
	}
	if err := c.BridgePub("hdn.h2.rtc.in", []byte("x")); err == nil || err.Error() != "host NATS is not connected" {
		t.Fatalf("BridgePub valid rtc suffix on disconnected host must report offline, got %v", err)
	}
}

// fakeNATSServer 是最小 NATS 文本协议服务端：握手期回 PONG，failPong 开启后吞掉 PING
// 使 nc.FlushTimeout 超时失败，用于验证 BridgeSub 的 flush 回滚。
func fakeNATSServer(t *testing.T, failPong *atomic.Bool) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		info := `INFO {"server_id":"fake","server_name":"fake","version":"2.10.0","proto":1,"host":"127.0.0.1","port":1,"max_payload":1048576}` + "\r\n"
		if _, err := conn.Write([]byte(info)); err != nil {
			return
		}
		br := bufio.NewReader(conn)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			if line == "PING" {
				if !failPong.Load() {
					if _, err := conn.Write([]byte("PONG\r\n")); err != nil {
						return
					}
				}
			}
		}
	}()
	return ln.Addr().String()
}

func TestBridgeSubFlushFailureRollsBackMapAndUnsubscribes(t *testing.T) {
	prevTimeout := bridgeFlushTimeout
	bridgeFlushTimeout = 80 * time.Millisecond
	t.Cleanup(func() { bridgeFlushTimeout = prevTimeout })

	var failPong atomic.Bool
	addr := fakeNATSServer(t, &failPong)
	nc, err := nats.Connect("nats://"+addr, nats.NoReconnect(), nats.Timeout(2*time.Second), nats.PingInterval(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()

	c := &Client{uid: "u1", hostID: "h1"}
	c.nc = nc

	// 正常订阅成功：map 有项、物理订阅存在。
	if err := c.BridgeSub("ok1", "s.*", "gen1"); err != nil {
		t.Fatalf("initial BridgeSub: %v", err)
	}
	if got := nc.NumSubscriptions(); got != 1 {
		t.Fatalf("NumSubscriptions after ok1 = %d, want 1", got)
	}

	// 新 subID flush 失败：报错且 map 不含该项、物理订阅已退订，旧订阅不受影响。
	failPong.Store(true)
	if err := c.BridgeSub("s2", "s.abc", "gen1"); err == nil {
		t.Fatal("BridgeSub must return flush error when server withholds PONG")
	}
	c.bridgeMu.Lock()
	_, hasS2 := c.bridgeSubs["s2"]
	_, hasOK1 := c.bridgeSubs["ok1"]
	mapLen := len(c.bridgeSubs)
	c.bridgeMu.Unlock()
	if hasS2 || !hasOK1 || mapLen != 1 {
		t.Fatalf("bridgeSubs after failed flush: len=%d hasS2=%v hasOK1=%v, want only ok1", mapLen, hasS2, hasOK1)
	}
	if got := nc.NumSubscriptions(); got != 1 {
		t.Fatalf("NumSubscriptions after failed flush = %d, want 1 (failed physical sub must unsubscribe)", got)
	}

	// 同 subID 覆盖订阅 flush 失败：新物理句柄退订，map 不留幽灵项。
	if err := c.BridgeSub("ok1", "aigc.jobs", "gen1"); err == nil {
		t.Fatal("overwrite BridgeSub must return flush error")
	}
	c.bridgeMu.Lock()
	_, hasOK1After := c.bridgeSubs["ok1"]
	mapLen = len(c.bridgeSubs)
	c.bridgeMu.Unlock()
	if hasOK1After || mapLen != 0 {
		t.Fatalf("bridgeSubs after failed overwrite: len=%d hasOK1=%v, want empty", mapLen, hasOK1After)
	}
	if got := nc.NumSubscriptions(); got != 0 {
		t.Fatalf("NumSubscriptions after failed overwrite = %d, want 0", got)
	}
	if c.bridgeOwner != "gen1" {
		t.Fatalf("bridgeOwner = %q, want gen1", c.bridgeOwner)
	}
}
