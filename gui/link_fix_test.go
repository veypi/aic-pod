package gui

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/veypi/aic-pod/exec/host"
)

func TestHostStreamHandleConcurrentSendCloseNoPanic(t *testing.T) {
	for iter := 0; iter < 200; iter++ {
		ctx, cancel := context.WithCancel(context.Background())
		// 缓冲刻意很小且塞满，验证 close 后 send 立即走 ctx.Done 返回而不阻塞/不 panic。
		h := &hostStreamHandle{ctx: ctx, cancel: cancel, input: make(chan []byte, 1)}
		h.input <- []byte("seed")

		var wg sync.WaitGroup
		stop := make(chan struct{})
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
						h.send([]byte("x"))
					}
				}
			}()
		}
		// 让并发 goroutine 先跑起来再 close，不做阻塞轮询。
		runtime.Gosched()
		h.close()
		close(stop)
		wg.Wait()
	}

	// 满缓冲下 close 后必须立即返回 false（不阻塞 2s）。
	ctx, cancel := context.WithCancel(context.Background())
	h := &hostStreamHandle{ctx: ctx, cancel: cancel, input: make(chan []byte, 1)}
	h.input <- []byte("full")
	h.close()
	start := time.Now()
	if h.send([]byte("late")) {
		t.Fatal("send on full closed stream must return false")
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("send after close blocked")
	}

	// ctx 未取消但缓冲满且消费端停滞：必须在有界超时内返回 false，而不是挂到 30 分钟流超时。
	prevTimeout := hostStreamSendTimeout
	hostStreamSendTimeout = 20 * time.Millisecond
	t.Cleanup(func() { hostStreamSendTimeout = prevTimeout })
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	h2 := &hostStreamHandle{ctx: ctx2, cancel: cancel2, input: make(chan []byte, 1)}
	h2.input <- []byte("seed")
	start = time.Now()
	if h2.send([]byte("stalled")) {
		t.Fatal("send to full stalled buffer must not report success")
	}
	if elapsed := time.Since(start); elapsed < 15*time.Millisecond || elapsed > 500*time.Millisecond {
		t.Fatalf("stalled send elapsed %v, want bounded near 20ms", elapsed)
	}
}

func TestHostBridgeRequestRemoved(t *testing.T) {
	if _, err := hostBridgeCall("host_request", []byte(`{"suffix":"s.ping","data":"hi"}`)); err == nil || !strings.Contains(err.Error(), "unsupported host bridge method") {
		t.Fatalf("host_request must be removed from host bridge, got %v", err)
	}
}

func TestClampHostToolTimeout(t *testing.T) {
	if clampHostToolTimeout(0) != 30000 || clampHostToolTimeout(-1) != 30000 {
		t.Fatal("non-positive timeout must default to 30s")
	}
	if clampHostToolTimeout(3600000) != 1800000 || clampHostToolTimeout(1800000) != 1800000 {
		t.Fatal("timeout must cap at 30min")
	}
	if clampHostToolTimeout(60000) != 60000 {
		t.Fatal("valid timeout must pass through")
	}
}

func TestHostIDPageScriptDoesNotTouchUIBridge(t *testing.T) {
	for _, id := range []string{"h_123", ""} {
		js := hostIDPageScript(id)
		if !strings.Contains(js, "window.aicHost.host_id=") || strings.Contains(js, "uiBridge") {
			t.Fatalf("unexpected hostIDPageScript(%q): %s", id, js)
		}
	}
}

func TestReconcileSessionCookieSemantics(t *testing.T) {
	t.Setenv("AIC_STATE_DIR", t.TempDir())
	oldAppHost := appHost
	appHost = &Host{}
	t.Cleanup(func() {
		appHost = oldAppHost
		guiSession.clear()
		host.SetSessionAuthProvider(nil)
	})

	platform := "https://example.test"
	// 1) refresh 在而 access 短暂缺失：不停 host、不清 provider、不清已缓存 session 与 host_id。
	host.SetSessionAuthProvider(func() *host.SessionAuth { return nil })
	guiSession.set(platform, "host_cached_1", "uid_1", "old_access")
	appHost.setHostID("host_cached_1")
	reconcileSessionWithCookies(func(name string) string {
		if name == "vb_refresh" {
			return "refresh_tok"
		}
		return ""
	})
	if _, _, _, access := guiSession.auth(); access != "old_access" {
		t.Fatalf("cached session must be kept when access temporarily missing, got %q", access)
	}
	if !host.HasSessionAuthProvider() || appHost.getHostID() != "host_cached_1" {
		t.Fatal("provider/hostID must not be cleared on transient access cookie gap")
	}

	// 2) refresh 缺失 = 登出：清 session、清 provider、清 host_id。
	reconcileSessionWithCookies(func(string) string { return "" })
	if _, _, _, access := guiSession.auth(); access != "" {
		t.Fatal("session must be cleared on missing refresh cookie")
	}
	if host.HasSessionAuthProvider() || appHost.getHostID() != "" {
		t.Fatal("provider/hostID must be cleared on sign out")
	}
}

func TestShouldEnterWorkspace(t *testing.T) {
	if !shouldEnterWorkspace("r", "a", true) {
		t.Fatal("third-party login window open with valid tokens must enter workspace")
	}
	if shouldEnterWorkspace("", "a", true) || shouldEnterWorkspace("r", "", true) || shouldEnterWorkspace("r", "a", false) {
		t.Fatal("incomplete login state or closed login window must not trigger enterWorkspace")
	}
}
