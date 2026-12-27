package gui

import (
	"testing"
	"time"
)

func TestRetryDelay(t *testing.T) {
	for attempt, want := range map[int32]time.Duration{
		0: 2 * time.Second, 1: 2 * time.Second, 2: 4 * time.Second,
		3: 8 * time.Second, 4: 16 * time.Second, 9: 16 * time.Second,
	} {
		if got := retryDelay(attempt); got != want {
			t.Fatalf("retryDelay(%d) = %v, want %v", attempt, got, want)
		}
	}
}

func TestRetryPlatformURLKeepsOriginAndPath(t *testing.T) {
	origin := "http://localhost:4002"
	got, ok := retryPlatformURL("http://localhost:4002/agents/aic/sessions/s1?q=1#h", origin)
	if !ok || got != "http://localhost:4002/agents/aic/sessions/s1?q=1#h" {
		t.Fatalf("站内失败地址应原样重试，得到 %q (%v)", got, ok)
	}
	for _, bad := range []string{
		"http://localhost:4000/agents/aic",
		"https://localhost:4002/agents/aic",
		"http://evil.example/agents/aic",
		"aic-shell://localhost/waiting.html",
		"about:blank",
	} {
		if _, ok := retryPlatformURL(bad, origin); ok {
			t.Fatalf("不应重试非平台地址: %s", bad)
		}
	}
}
