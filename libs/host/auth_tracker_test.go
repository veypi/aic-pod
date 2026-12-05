package host

import (
	"testing"
	"time"
)

// 平台侧几十秒的临时鉴权故障不该打死一台健康设备：连续拒绝累计到上限
// 且跨过时间窗才判死。
func TestAuthTrackerFatalOnlyAfterLimitAndWindow(t *testing.T) {
	tr := &authTracker{}
	start := time.Now()
	// 上限之前不判死。
	for i := 1; i < authRejectLimit; i++ {
		strikes, fatal := tr.classify(start)
		if fatal {
			t.Fatalf("classify = fatal true at strike %d, want false", strikes)
		}
	}
	// 达到上限但仍在时间窗内：不判死。
	strikes, fatal := tr.classify(start.Add(authRejectWindow / 2))
	if strikes != authRejectLimit {
		t.Fatalf("strikes = %d, want %d", strikes, authRejectLimit)
	}
	if fatal {
		t.Fatal("classify = fatal true inside window, want false")
	}
	// 达到上限且跨过时间窗：判死。
	if _, fatal = tr.classify(start.Add(authRejectWindow + time.Second)); !fatal {
		t.Fatal("classify = fatal false after limit+window, want true")
	}
}

// 连接成功后拒绝计数清零。
func TestAuthTrackerResetRejects(t *testing.T) {
	tr := &authTracker{}
	now := time.Now()
	tr.classify(now)
	tr.classify(now)
	tr.resetRejects()
	strikes, fatal := tr.classify(now)
	if strikes != 1 {
		t.Fatalf("strikes after reset = %d, want 1", strikes)
	}
	if fatal {
		t.Fatal("classify = fatal true right after reset, want false")
	}
}
