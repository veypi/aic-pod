package pod

import (
	"fmt"
	"testing"
	"time"

	"github.com/veypi/aic-pod/core/cfg"
)

// 测试替身：退避重试单测不向真实用户目录写 state.json
// （noteStartFailureFn 生产实现为 host.NoteStartFailure）。
func init() {
	noteStartFailureFn = func(cfg.Options, error, bool) {}
}

func TestNextRetryDelay(t *testing.T) {
	cases := []struct {
		delay, max, want time.Duration
	}{
		{5 * time.Second, 5 * time.Minute, 10 * time.Second},
		{3 * time.Minute, 5 * time.Minute, 5 * time.Minute},
		{5 * time.Minute, 5 * time.Minute, 5 * time.Minute}, // 封顶后保持
		{1 * time.Second, 1 * time.Second, 1 * time.Second},
	}
	for i, c := range cases {
		if got := nextRetryDelay(c.delay, c.max); got != c.want {
			t.Errorf("case %d: nextRetryDelay(%v, %v) = %v, want %v", i, c.delay, c.max, got, c.want)
		}
	}
}

// neverStale：测试里重试循环不过期。
func neverStale() bool { return false }

func TestRetryHostStartWith_FirstTrySuccess(t *testing.T) {
	calls := 0
	var sleeps []time.Duration
	start := func(cfg.Options) error {
		calls++
		return nil
	}
	sleep := func(d time.Duration) { sleeps = append(sleeps, d) }
	retryHostStartWith(&cfg.Options{}, start, sleep, time.Second, time.Minute, neverStale)
	if calls != 1 {
		t.Fatalf("start called %d times, want 1", calls)
	}
	if len(sleeps) != 1 {
		t.Fatalf("sleep called %d times, want 1 (initial delay before first try)", len(sleeps))
	}
}

// TestRetryHostStartWith_StaleStops：被 StopHost 过期后不得再起 host。
func TestRetryHostStartWith_StaleStops(t *testing.T) {
	calls := 0
	start := func(cfg.Options) error {
		calls++
		return nil
	}
	retryHostStartWith(&cfg.Options{}, start, func(time.Duration) {}, time.Second, time.Minute, func() bool { return true })
	if calls != 0 {
		t.Fatalf("stale loop must not start host, got %d", calls)
	}
}

func TestRetryHostStartWith_Backoff(t *testing.T) {
	calls := 0
	var sleeps []time.Duration
	start := func(cfg.Options) error {
		calls++
		if calls < 4 {
			return fmt.Errorf("nats connect: nats: Authorization Violation")
		}
		return nil
	}
	retryHostStartWith(&cfg.Options{}, start, func(d time.Duration) { sleeps = append(sleeps, d) }, time.Second, time.Minute, neverStale)
	if calls != 4 {
		t.Fatalf("start called %d times, want 4 (3 failures + 1 success)", calls)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	if len(sleeps) != len(want) {
		t.Fatalf("sleeps = %v, want %v", sleeps, want)
	}
	for i, d := range sleeps {
		if d != want[i] {
			t.Errorf("sleep[%d] = %v, want %v", i, d, want[i])
		}
	}
}

func TestRetryHostStartWith_PermanentAbort(t *testing.T) {
	for _, msg := range []string{"key is empty — bind a device first", "host already running"} {
		calls := 0
		start := func(cfg.Options) error {
			calls++
			return fmt.Errorf("%s", msg)
		}
		retryHostStartWith(&cfg.Options{}, start, func(time.Duration) {}, time.Second, time.Minute, neverStale)
		if calls != 1 {
			t.Errorf("%q: start called %d times, want 1 (abort on permanent error)", msg, calls)
		}
	}
}

func TestIsPermanentStartErr(t *testing.T) {
	if !isPermanentStartErr(fmt.Errorf("key is empty — bind a device first")) {
		t.Error("key is empty should be permanent")
	}
	if !isPermanentStartErr(fmt.Errorf("invalid credential key")) {
		t.Error("invalid credential key should be permanent")
	}
	if !isPermanentStartErr(fmt.Errorf("invalid credential key version")) {
		t.Error("invalid credential key version should be permanent")
	}
	if !isPermanentStartErr(fmt.Errorf("host already running")) {
		t.Error("already running should be permanent")
	}
	if isPermanentStartErr(fmt.Errorf("nats connect: nats: Authorization Violation")) {
		t.Error("auth violation is transient and must retry")
	}
	if isPermanentStartErr(fmt.Errorf("connect: connection refused")) {
		t.Error("network error is transient and must retry")
	}
	if isPermanentStartErr(nil) {
		t.Error("nil is not an error")
	}
}
