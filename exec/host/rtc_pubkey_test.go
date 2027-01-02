package host

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/exec/rtc"
)

func TestStartRTCRefreshesRotatedPlatformPubKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(cfg.StateDirEnv, t.TempDir())
	pub1, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub2, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	current := pub1
	failFetch := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != protocolInfoPath {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		p, fail := current, failFetch
		mu.Unlock()
		if fail {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"rtc_ticket_pubkey":"` + base64.RawURLEncoding.EncodeToString(p) + `"}`))
	}))
	defer srv.Close()

	c := New(Options{Host: srv.URL, WorkDir: t.TempDir()})
	t.Cleanup(func() { _ = c.Close() })
	c.hostID, c.uid = "host_1", "user_1"

	if err := c.startRTC(); err != nil {
		t.Fatalf("first startRTC: %v", err)
	}
	svc1 := c.rtcSvc
	if svc1 == nil || string(c.rtcPubKey) != string(pub1) {
		t.Fatalf("initial pubkey/svc mismatch")
	}

	// 公钥未变：幂等复用同一实例
	if err := c.startRTC(); err != nil || c.rtcSvc != svc1 {
		t.Fatalf("same pubkey must reuse svc: err=%v changed=%v", err, c.rtcSvc != svc1)
	}

	// 平台重启换钥：重连 startRTC 自动换新 svc 与新公钥
	mu.Lock()
	current = pub2
	mu.Unlock()
	if err := c.startRTC(); err != nil {
		t.Fatalf("rotated startRTC: %v", err)
	}
	svc2 := c.rtcSvc
	if svc2 == nil || svc2 == svc1 || string(c.rtcPubKey) != string(pub2) {
		t.Fatalf("rotated pubkey did not rebuild rtcSvc")
	}

	// 拉取失败但有现成服务：保留现有服务不中断
	mu.Lock()
	failFetch = true
	mu.Unlock()
	if err := c.startRTC(); err != nil {
		t.Fatalf("fetch failure with existing svc must not error: %v", err)
	}
	if c.rtcSvc != svc2 {
		t.Fatalf("fetch failure must keep existing svc")
	}
}

// stopRTC 发生在锁外 HTTP 拉公钥期间时，迟到的 startRTC 不得把新服务写回复活。
func TestStartRTCConcurrentStopDoesNotResurrect(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(cfg.StateDirEnv, t.TempDir())
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-release:
		case <-time.After(2 * time.Second):
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"rtc_ticket_pubkey":"` + base64.RawURLEncoding.EncodeToString(pub) + `"}`))
	}))
	defer srv.Close()

	c := New(Options{Host: srv.URL, WorkDir: t.TempDir()})
	c.hostID, c.uid = "host_1", "user_1"
	done := make(chan error, 1)
	go func() { done <- c.startRTC() }()
	<-started
	c.stopRTC()
	close(release)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("superseded startRTC must return error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("startRTC did not finish after release")
	}
	if c.rtcSvc != nil || len(c.rtcPubKey) != 0 {
		t.Fatalf("stopped client got resurrected rtcSvc: %+v", c.rtcSvc)
	}
}

// 已有 svc 时 ensureRTC 不再重复拉公钥；换钥/关闭清理缓存时只清对应 svc 的连接。
func TestEnsureRTCReuseAndCacheEviction(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(cfg.StateDirEnv, t.TempDir())
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	fetches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fetches++
		mu.Unlock()
		_, _ = w.Write([]byte(`{"rtc_ticket_pubkey":"` + base64.RawURLEncoding.EncodeToString(pub) + `"}`))
	}))
	defer srv.Close()

	c := New(Options{Host: srv.URL, WorkDir: t.TempDir()})
	c.hostID, c.uid = "host_1", "user_1"
	if err := c.startRTC(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		svc, err := c.ensureRTC()
		if err != nil || svc != c.rtcSvc {
			t.Fatalf("ensureRTC failed: %v", err)
		}
	}
	mu.Lock()
	gotFetches := fetches
	mu.Unlock()
	if gotFetches != 1 {
		t.Fatalf("ensureRTC refetched pubkey: fetches=%d, want 1", gotFetches)
	}

	svc := c.rtcSvc
	conn1, conn2 := &rtc.ToolConn{}, &rtc.ToolConn{}
	keyA, keyB := remoteToolConnKey("target_a", "s1", "a1"), remoteToolConnKey("target_b", "s1", "a1")
	c.rtcConns = map[string]remoteToolConn{
		keyA: {svc: svc, conn: conn1},
		keyB: {svc: svc, conn: conn2},
	}
	c.evictRemoteConn(keyA, conn2) // 非同一连接不得误删
	if c.rtcConns[keyA].conn != conn1 {
		t.Fatal("evictRemoteConn deleted wrong conn")
	}
	c.evictRemoteConn(keyA, conn1)
	if _, ok := c.rtcConns[keyA]; ok {
		t.Fatal("evictRemoteConn did not delete matching conn")
	}
	c.clearRemoteConns(svc)
	if len(c.rtcConns) != 0 {
		t.Fatalf("clearRemoteConns left entries: %d", len(c.rtcConns))
	}
	c.stopRTC()
}
