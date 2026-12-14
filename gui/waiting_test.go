package gui

import (
	"strings"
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

func TestWaitingHTML(t *testing.T) {
	page := waitingHTML("http://localhost:4002", "zh-CN")
	for _, want := range []string{"正在连接平台", "http://localhost:4002", "稍后自动重试"} {
		if !strings.Contains(page, want) {
			t.Fatalf("等待页缺 %q", want)
		}
	}
	if !strings.Contains(waitingHTML("http://h", "en-US"), "Connecting to the platform") {
		t.Fatal("英文等待页没出来")
	}
	if strings.Contains(waitingHTML("http://h/<script>alert(1)</script>", "en-US"), "<script>") {
		t.Fatal("平台地址里的尖括号没转义")
	}
}
