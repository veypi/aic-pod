package host

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/exec/rtc"
)

func TestRemoteConnCacheSeparatesSessionsAndAgents(t *testing.T) {
	svc := &rtc.Service{}
	c := &Client{rtcSvc: svc}

	// 直接用 getOrOpenRemoteConnWith 验证 (target, session, agent) 组合键与 svc 绑定。
	calls := atomic.Int32{}
	open := func(context.Context) (*rtc.ToolConn, error) {
		calls.Add(1)
		return &rtc.ToolConn{}, nil
	}
	svcPtr := svc
	key1 := remoteToolConnKey("target", "s1", "a1")
	key2 := remoteToolConnKey("target", "s2", "a1")
	key3 := remoteToolConnKey("target", "s1", "a2")

	c1, err := c.getOrOpenRemoteConnWith(context.Background(), svcPtr, key1, open)
	if err != nil {
		t.Fatal(err)
	}
	c1b, err := c.getOrOpenRemoteConnWith(context.Background(), svcPtr, key1, open)
	if err != nil || c1b != c1 {
		t.Fatal("same session/agent must reuse cached connection")
	}
	c2, _ := c.getOrOpenRemoteConnWith(context.Background(), svcPtr, key2, open)
	c3, _ := c.getOrOpenRemoteConnWith(context.Background(), svcPtr, key3, open)
	if c2 == c1 || c3 == c1 || c2 == c3 {
		t.Fatal("different session/agent must not share connection lease")
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 3 dials for 3 distinct keys, got %d", calls.Load())
	}

	// clearRemoteConns 清掉该 svc 下所有会话条目；evictRemoteConn 只删精确 key。
	c.clearRemoteConns(svcPtr)
	if len(c.rtcConns) != 0 {
		t.Fatalf("clearRemoteConns left %d entries", len(c.rtcConns))
	}
}

func TestRemoteConnConcurrentColdOpenMergesDial(t *testing.T) {
	c := &Client{}
	svc := &rtc.Service{}
	c.rtcSvc = svc
	key := remoteToolConnKey("target", "s1", "a1")

	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	conn := &rtc.ToolConn{}
	open := func(context.Context) (*rtc.ToolConn, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return conn, nil
	}

	const n = 16
	results := make([]*rtc.ToolConn, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		results[0], errs[0] = c.getOrOpenRemoteConnWith(context.Background(), svc, key, open)
	}()
	<-started
	wg.Add(n - 1)
	for i := 1; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = c.getOrOpenRemoteConnWith(context.Background(), svc, key, open)
		}(i)
	}
	close(release)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("concurrent cold open must dial once, got %d", calls.Load())
	}
	for i := 0; i < n; i++ {
		if errs[i] != nil || results[i] != conn {
			t.Fatalf("caller %d got wrong result: conn=%v err=%v", i, results[i], errs[i])
		}
	}

	// 失败占位共享错误且不污染缓存，下一次可重试成功。
	badKey := remoteToolConnKey("target", "s2", "a1")
	wantErr := errors.New("dial failed")
	_, err := c.getOrOpenRemoteConnWith(context.Background(), svc, badKey, func(context.Context) (*rtc.ToolConn, error) { return nil, wantErr })
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected dial error, got %v", err)
	}
	c2, err := c.getOrOpenRemoteConnWith(context.Background(), svc, badKey, func(context.Context) (*rtc.ToolConn, error) { return conn, nil })
	if err != nil || c2 != conn {
		t.Fatalf("retry after failed dial should succeed: %v", err)
	}
}

func TestRemoteConnOpenDiscardsWhenServiceReplaced(t *testing.T) {
	c := &Client{}
	svc1 := &rtc.Service{}
	svc2 := &rtc.Service{}
	c.rtcSvc = svc2 // svc 已换，旧拨号结果不入缓存
	_, err := c.getOrOpenRemoteConnWith(context.Background(), svc1, remoteToolConnKey("target", "s1", "a1"), func(context.Context) (*rtc.ToolConn, error) {
		return &rtc.ToolConn{}, nil
	})
	if err == nil {
		t.Fatal("stale svc open must fail instead of caching")
	}
	if len(c.rtcConns) != 0 {
		t.Fatal("stale svc conn must not be cached")
	}
}

func TestRefreshRTCOnReconnectRebuildsServiceAndClearsOldConns(t *testing.T) {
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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		p := current
		mu.Unlock()
		_, _ = w.Write([]byte(`{"rtc_ticket_pubkey":"` + base64.RawURLEncoding.EncodeToString(p) + `"}`))
	}))
	defer srv.Close()

	c := New(Options{Host: srv.URL, WorkDir: t.TempDir(), RTC: true})
	t.Cleanup(func() { _ = c.Close() })
	c.hostID, c.uid = "host_1", "user_1"
	if err := c.startRTC(); err != nil {
		t.Fatal(err)
	}
	oldSvc := c.rtcSvc
	c.rtcConns = map[string]remoteToolConn{
		remoteToolConnKey("t", "s1", "a1"): {svc: oldSvc, conn: &rtc.ToolConn{}},
	}

	// 平台换钥后触发重连刷新：svc 重建且旧连接缓存被清空。
	mu.Lock()
	current = pub2
	mu.Unlock()
	c.refreshRTCOnReconnect()
	if c.rtcSvc == nil || c.rtcSvc == oldSvc {
		t.Fatal("reconnect refresh must rebuild rtcSvc with rotated pubkey")
	}
	if len(c.rtcConns) != 0 {
		t.Fatalf("old svc conns must be cleared on pubkey rotation, got %d", len(c.rtcConns))
	}
}
