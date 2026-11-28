package host

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// provider 取不到 token 时，token handler 必须把失败记进 tracker ——
// 鉴权拒绝的「暂时性 vs 真失效」判定完全依赖这条事实。
// 记漏了就会把断网当成凭证吊销，设备再也回不来（2026-11-28 断网实测）。
func TestSessionTokenHandlerRecordsProviderFailure(t *testing.T) {
	c := newSessionTestClient(t, sessionTestOptions(sessionTestUIDA, func(context.Context) (string, error) {
		return "", fmt.Errorf("refresh unavailable")
	}))
	if token := c.natsTokenHandler(); token != "" {
		t.Fatalf("provider failure returned token %q, want empty", token)
	}
	transient, reason, strikes, fatal := c.auth.classify(time.Now())
	if !transient {
		t.Fatalf("classify = transient false, want true (reason %q)", reason)
	}
	if fatal {
		t.Fatal("classify = fatal true, want false")
	}
	if strikes != 0 {
		t.Fatalf("strikes = %d, want 0", strikes)
	}
}

// provider 恢复后，token handler 必须把成功也记进 tracker ——
// 否则恢复后的第一次鉴权拒绝仍会被当成暂时故障，掩盖真实的凭证吊销。
func TestSessionTokenHandlerRecordsProviderSuccess(t *testing.T) {
	c := newSessionTestClient(t, sessionTestOptions(sessionTestUIDA, func(context.Context) (string, error) {
		return sessionTestJWT(sessionTestUIDA, "access", 0), nil
	}))
	if token := c.natsTokenHandler(); token == "" {
		t.Fatal("provider success returned empty token")
	}
	transient, _, strikes, _ := c.auth.classify(time.Now())
	if transient {
		t.Fatal("classify = transient true after provider success, want false")
	}
	if strikes != 1 {
		t.Fatalf("strikes = %d, want 1", strikes)
	}
}
