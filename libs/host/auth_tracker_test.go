package host

import (
	"errors"
	"testing"
	"time"
)

// 取 token 失败（断网/平台不可达）导致的鉴权拒绝是暂时性的：
// 不得判死、不得累计拒绝次数——网络恢复后应能自动接回（2026-11-28 断网实测）。
func TestAuthTrackerTransientWhenTokenUnavailable(t *testing.T) {
	tr := &authTracker{}
	tr.noteTokenError(errors.New("平台不可达"))
	now := time.Now()
	for i := 0; i < 5; i++ {
		transient, reason, strikes, fatal := tr.classify(now)
		if !transient {
			t.Fatalf("classify = transient false, want true (reason %q)", reason)
		}
		if fatal {
			t.Fatal("classify = fatal true, want false")
		}
		if strikes != 0 {
			t.Fatalf("classify strikes = %d, want 0", strikes)
		}
	}
}

// 提供了有效 token 仍被拒：是真凭证问题，累计到上限且跨过时间窗才判死。
func TestAuthTrackerFatalOnlyAfterLimitAndWindow(t *testing.T) {
	tr := &authTracker{}
	tr.noteTokenOK()
	start := time.Now()
	// 上限之前不判死。
	for i := 1; i < authRejectLimit; i++ {
		transient, _, strikes, fatal := tr.classify(start)
		if transient {
			t.Fatal("classify = transient true, want false")
		}
		if fatal {
			t.Fatalf("classify = fatal true at strike %d, want false", strikes)
		}
	}
	// 达到上限但仍在时间窗内：不判死。
	_, _, strikes, fatal := tr.classify(start.Add(authRejectWindow / 2))
	if strikes != authRejectLimit {
		t.Fatalf("strikes = %d, want %d", strikes, authRejectLimit)
	}
	if fatal {
		t.Fatal("classify = fatal true inside window, want false")
	}
	// 达到上限且跨过时间窗：判死。
	_, _, _, fatal = tr.classify(start.Add(authRejectWindow + time.Second))
	if !fatal {
		t.Fatal("classify = fatal false after limit+window, want true")
	}
}

// 连接成功后拒绝计数清零。
func TestAuthTrackerResetRejects(t *testing.T) {
	tr := &authTracker{}
	tr.noteTokenOK()
	now := time.Now()
	tr.classify(now)
	tr.classify(now)
	tr.resetRejects()
	tr.noteTokenOK()
	_, _, strikes, fatal := tr.classify(now)
	if strikes != 1 {
		t.Fatalf("strikes after reset = %d, want 1", strikes)
	}
	if fatal {
		t.Fatal("classify = fatal true right after reset, want false")
	}
}

// token 由失败转为成功（网络恢复）后，之前的拒绝不得再被当成凭证问题。
func TestAuthTrackerTokenRecoveryClearsRejectionHistory(t *testing.T) {
	tr := &authTracker{}
	tr.noteTokenError(errors.New("平台不可达"))
	now := time.Now()
	transient, _, _, _ := tr.classify(now)
	if !transient {
		t.Fatal("classify = transient false while token unavailable, want true")
	}
	tr.noteTokenOK()
	transient, _, strikes, _ := tr.classify(now)
	if transient {
		t.Fatal("classify = transient true after token recovery, want false")
	}
	if strikes != 1 {
		t.Fatalf("strikes = %d, want 1 (history must not carry over)", strikes)
	}
}
