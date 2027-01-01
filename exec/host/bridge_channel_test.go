package host

import (
	"context"
	"testing"
	"time"
)

func TestBridgeChannelValidationAndLifecycle(t *testing.T) {
	validSubs := []string{"s.*", "s.*.stream", "s.abc123.stream", "aigc.>", "hdn.123456789012345678901234567890123456.rtc.in"}
	for _, s := range validSubs {
		if !validBridgeSuffix(s, true) {
			t.Fatalf("valid subscription suffix rejected: %q", s)
		}
	}
	invalidSubs := []string{
		"", " s.*", "s.* ", ".s", "s.", "s..x", "a b",
		"hdn.123456789012345678901234567890123456.tools.req", // 禁止网页截走 host 工具请求
		"hup.caps", "foo.hup.presence", "$SYS.REQ", "s.a;b",
	}
	for _, s := range invalidSubs {
		if validBridgeSuffix(s, true) {
			t.Fatalf("unsafe/control suffix accepted: %q", s)
		}
	}
	if validBridgeSuffix("hdn.x.*.rtc.in", false) || validBridgeSuffix("hdn.x.rtc.in", false) == false {
		t.Fatal("publish suffix wildcard flag semantics broken")
	}

	// 未连接时订阅与状态检查必须明确报错而不 panic。
	c := &Client{uid: "u1", hostID: "h1"}
	if err := c.BridgeSub("s1", "s.*"); err == nil {
		t.Fatal("BridgeSub on disconnected host must fail")
	}
	st := c.BridgeStatus()
	if st["connected"] != false || st["host_id"] != "h1" {
		t.Fatalf("BridgeStatus = %v", st)
	}
	c.bridgeSubs = map[string]bridgeSubEntry{"s1": {suffix: "s.*"}}
	c.BridgeUnsub("s1")
	if len(c.bridgeSubs) != 0 {
		t.Fatal("BridgeUnsub must delete map entry even when handle nil")
	}

	// 无连接请求有界失败。
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := c.BridgeRequest(ctx, "s.ping", []byte("x"), time.Second); err == nil {
		t.Fatal("BridgeRequest on disconnected host must fail")
	}
}
