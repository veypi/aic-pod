package execution

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/veypi/vbox"
	vshnet "github.com/veypi/vsh/network"
)

// fakeResolver 把任意主机名解析为公网 IP（绕过私网阻断，专注测规则表/审计）。
type fakeResolver struct{}

func (fakeResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
}

// hijackDial 把所有连接导向测试 server（公网语义的本地替身）。
func hijackDial(server *httptest.Server) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", server.Listener.Addr().String())
	}
}

func TestNetClientPrivateBlocked(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "should-not-reach")
	}))
	defer server.Close()
	var audits []NetAudit
	c := NewNetClient(NetClientConfig{
		Audit: func(a NetAudit) { audits = append(audits, a) },
	})
	// httptest 监听 127.0.0.1——loopback 必须被阻断（验收 5）。
	_, err := c.Do(context.Background(), &vshnet.Request{Method: "GET", URL: server.URL})
	var denied *vshnet.AccessDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("loopback should be blocked: %v", err)
	}
	// 审计字段齐全：Blocked + Reason + 耗时。
	if len(audits) != 1 || !audits[0].Blocked || audits[0].Reason == "" {
		t.Fatalf("audit = %+v", audits)
	}
	// 链路本地（云 metadata）显式阻断。
	_, err = c.Do(context.Background(), &vshnet.Request{Method: "GET", URL: "http://169.254.169.254/latest/meta-data"})
	if !errors.As(err, &denied) {
		t.Fatalf("link-local should be blocked: %v", err)
	}
}

func TestSSRFBlockedIPCoversCGNATAndMappedIPv4(t *testing.T) {
	t.Parallel()
	cases := []struct {
		ip      string
		blocked bool
	}{
		{"100.64.0.0", true},
		{"100.64.1.2", true},
		{"100.127.255.255", true},
		{"100.63.255.255", false},
		{"100.128.0.0", false},
		{"::ffff:100.64.1.2", true},
		{"::ffff:10.1.2.3", true},
		{"8.8.8.8", false},
	}
	for _, tc := range cases {
		addr, err := netip.ParseAddr(tc.ip)
		if err != nil {
			t.Fatal(err)
		}
		if got := ssrfBlockedIP(addr); got != tc.blocked {
			t.Fatalf("ssrfBlockedIP(%s) = %v, want %v", tc.ip, got, tc.blocked)
		}
	}
}

func TestNetClientCGNATBlockedEndToEnd(t *testing.T) {
	t.Parallel()
	c := NewNetClient(NetClientConfig{})
	_, err := c.Do(context.Background(), &vshnet.Request{Method: "GET", URL: "http://100.64.0.1/"})
	var denied *vshnet.AccessDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("CGNAT request error = %v, want AccessDeniedError", err)
	}
}

type scriptedResolver struct {
	mu    sync.Mutex
	calls int
	seq   [][]string
}

func (r *scriptedResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	idx := r.calls
	r.calls++
	if idx >= len(r.seq) {
		idx = len(r.seq) - 1
	}
	out := make([]net.IPAddr, 0, len(r.seq[idx]))
	for _, ipStr := range r.seq[idx] {
		out = append(out, net.IPAddr{IP: net.ParseIP(ipStr)})
	}
	return out, nil
}

func TestNetClientDialPinsIPAndRejectsRebinding(t *testing.T) {
	t.Parallel()
	t.Run("pins resolved IP literal", func(t *testing.T) {
		resolver := &scriptedResolver{seq: [][]string{{"93.184.216.34"}}}
		var dialedAddrs []string
		c := NewNetClient(NetClientConfig{
			Resolver: resolver,
			DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
				dialedAddrs = append(dialedAddrs, addr)
				left, _ := net.Pipe()
				return left, nil
			},
		})
		conn, err := c.dialChecked(context.Background(), "tcp", "example.com:80", "http://example.com/")
		if err != nil {
			t.Fatalf("dialChecked = %v", err)
		}
		_ = conn.Close()
		if len(dialedAddrs) != 1 || dialedAddrs[0] != "93.184.216.34:80" {
			t.Fatalf("dialedAddrs = %v, want pinned [93.184.216.34:80]", dialedAddrs)
		}
	})
}

type trackingConn struct {
	net.Conn
	closed *atomic.Int32
}

func (c *trackingConn) Close() error {
	if c.closed.Add(1) == 1 {
		return c.Conn.Close()
	}
	return nil
}

func TestNetClientDialCheckedRacesMultiIPWithSingleIPTimeout(t *testing.T) {
	t.Parallel()
	ips := []string{"203.0.113.1", "198.51.100.2", "192.0.2.3"}
	resolver := &scriptedResolver{seq: [][]string{ips}}
	var mu sync.Mutex
	var dialed []string
	firstDone := make(chan struct{})

	c := NewNetClient(NetClientConfig{
		Resolver: resolver,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			mu.Lock()
			dialed = append(dialed, addr)
			mu.Unlock()
			if addr == "203.0.113.1:80" {
				// 首 IP 模拟 SYN DROP 黑洞：阻塞到 ctx 取消才返回。
				<-ctx.Done()
				close(firstDone)
				return nil, ctx.Err()
			}
			left, right := net.Pipe()
			_ = right.Close()
			return left, nil
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	conn, err := c.dialChecked(ctx, "tcp", "example.com:80", "http://example.com/")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("dialChecked must succeed via second IP, got %v", err)
	}
	_ = conn.Close()
	if elapsed > 2*time.Second {
		t.Fatalf("dialChecked took %v, want far below parent 30s timeout (and per-IP 5s)", elapsed)
	}
	mu.Lock()
	gotAddrs := append([]string(nil), dialed...)
	mu.Unlock()
	for _, a := range gotAddrs {
		if strings.Contains(a, "example.com") {
			t.Fatalf("DialContext must receive verified IP literal:port, got %q", a)
		}
	}
	// 胜者返回后必须取消黑洞尝试的 ctx，不允许后台残留阻塞协程。
	select {
	case <-firstDone:
	case <-time.After(1 * time.Second):
		t.Fatal("blackhole first IP dial context was not canceled after winner returned")
	}
}

func TestNetClientDialCheckedValidatesAllIPsBeforeRacing(t *testing.T) {
	t.Parallel()
	// 首 IP 公网、后续含私网：必须在拨号前全部校验拒绝，绝不能先竞速放行。
	resolver := &scriptedResolver{seq: [][]string{{"203.0.113.1", "10.0.0.9"}}}
	var dialCalls atomic.Int32
	c := NewNetClient(NetClientConfig{
		Resolver: resolver,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			dialCalls.Add(1)
			l, _ := net.Pipe()
			return l, nil
		},
	})
	_, err := c.dialChecked(context.Background(), "tcp", "mixed.example:80", "http://mixed.example/")
	var denied *vshnet.AccessDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("mixed public+private resolution must fail AccessDeniedError, got %v", err)
	}
	if dialCalls.Load() != 0 {
		t.Fatalf("DialContext called %d times despite blocked private IP, want 0", dialCalls.Load())
	}
}

func TestNetClientDialCheckedLateConnClosedByReaper(t *testing.T) {
	t.Parallel()
	resolver := &scriptedResolver{seq: [][]string{{"203.0.113.1", "198.51.100.2"}}}
	var lateClosed atomic.Int32
	releaseLate := make(chan struct{})
	lateStarted := make(chan struct{})
	c := NewNetClient(NetClientConfig{
		Resolver: resolver,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			if addr == "203.0.113.1:80" {
				close(lateStarted)
				// 模拟忽略 ctx 的慢拨号，在胜者返回后才迟到建立连接。
				<-releaseLate
				l, r := net.Pipe()
				_ = r.Close()
				return &trackingConn{Conn: l, closed: &lateClosed}, nil
			}
			<-lateStarted
			l, r := net.Pipe()
			_ = r.Close()
			return l, nil
		},
	})
	conn, err := c.dialChecked(context.Background(), "tcp", "late.example:80", "http://late.example/")
	if err != nil {
		t.Fatalf("dialChecked = %v", err)
	}
	_ = conn.Close()
	close(releaseLate)
	deadline := time.Now().Add(1 * time.Second)
	for lateClosed.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if lateClosed.Load() != 1 {
		t.Fatalf("late connection closed count = %d, want 1", lateClosed.Load())
	}
}

func TestNetClientDialCheckedParentCancelExitsAndCapsInFlight(t *testing.T) {
	t.Parallel()
	ips := []string{"203.0.113.1", "198.51.100.2", "192.0.2.3", "203.0.113.4", "198.51.100.5"}
	resolver := &scriptedResolver{seq: [][]string{ips}}
	var active, maxActive atomic.Int32
	startedAll := make(chan struct{})

	c := NewNetClient(NetClientConfig{
		Resolver: resolver,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			n := active.Add(1)
			defer active.Add(-1)
			for {
				m := maxActive.Load()
				if n <= m || maxActive.CompareAndSwap(m, n) {
					break
				}
			}
			if n == dialMaxInFlight {
				select {
				case <-startedAll:
				default:
					close(startedAll)
				}
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resCh := make(chan error, 1)
	go func() {
		conn, err := c.dialChecked(ctx, "tcp", "cancel.example:80", "http://cancel.example/")
		if conn != nil {
			_ = conn.Close()
		}
		resCh <- err
	}()

	select {
	case <-startedAll:
	case <-time.After(2 * time.Second):
		t.Fatal("initial in-flight window did not start")
	}
	cancel()
	select {
	case err := <-resCh:
		if err == nil {
			t.Fatal("dialChecked must fail after parent ctx cancel")
		}
	case <-time.After(1 * time.Second):
		t.Fatal("dialChecked did not exit promptly on parent ctx cancel")
	}
	if maxActive.Load() > dialMaxInFlight {
		t.Fatalf("max concurrent in-flight dials = %d, want <= %d", maxActive.Load(), dialMaxInFlight)
	}
	t.Run("rebinding flip to private rejected before dial", func(t *testing.T) {
		// 第一次解析（checkTarget）返回公网，第二次解析（拨号阶段）返回回环。
		resolver := &scriptedResolver{seq: [][]string{{"93.184.216.34"}, {"127.0.0.1"}}}
		dialCalls := 0
		c := NewNetClient(NetClientConfig{
			Resolver: resolver,
			DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
				dialCalls++
				left, _ := net.Pipe()
				return left, nil
			},
		})
		_, err := c.Do(context.Background(), &vshnet.Request{Method: "GET", URL: "http://rebind.example/x"})
		var denied *vshnet.AccessDeniedError
		if !errors.As(err, &denied) {
			t.Fatalf("rebinding Do error = %v, want AccessDeniedError", err)
		}
		if dialCalls != 0 {
			t.Fatalf("DialContext called %d times during rebinding, want 0", dialCalls)
		}
	})
}

func TestNetClientRuleTableDeny(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ok")
	}))
	defer server.Close()
	rules := vbox.NetRuleSet{
		Rules:   []vbox.NetRule{{HostPort: "example.com:80", Allow: false}},
		Default: true, // net_policy open
	}
	c := NewNetClient(NetClientConfig{
		Rules:       func(context.Context) vbox.NetRuleSet { return rules },
		Resolver:    fakeResolver{},
		DialContext: hijackDial(server),
	})
	// deny 行命中 → 拒且引导 grant。
	_, err := c.Do(context.Background(), &vshnet.Request{Method: "GET", URL: "http://example.com/x"})
	if err == nil || !strings.Contains(err.Error(), "grant net") {
		t.Fatalf("deny rule = %v", err)
	}
	// 未命中 → default open 放行。
	resp, err := c.Do(context.Background(), &vshnet.Request{Method: "GET", URL: "http://other.com/x"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || strings.TrimSpace(string(resp.Body)) != "ok" {
		t.Fatalf("resp = %d %q", resp.StatusCode, resp.Body)
	}
}

// TestNetClientRulesReceivesCtx 规则表快照源收到 Do 的 ctx（M3c per-session
// 修复的底座：Engine.Exec 注入的会话键经此传到 Rules）。
func TestNetClientRulesReceivesCtx(t *testing.T) {
	t.Parallel()
	type markKey struct{}
	c := NewNetClient(NetClientConfig{
		Rules: func(ctx context.Context) vbox.NetRuleSet {
			if v, _ := ctx.Value(markKey{}).(string); v != "marked" {
				t.Errorf("Rules ctx marker = %q, want marked", v)
			}
			return vbox.NetRuleSet{Default: false} // 规则表兜底拒——不进网络
		},
		Resolver: fakeResolver{},
	})
	ctx := context.WithValue(context.Background(), markKey{}, "marked")
	_, err := c.Do(ctx, &vshnet.Request{Method: "GET", URL: "http://example.com/x"})
	if err == nil || !strings.Contains(err.Error(), "grant net") {
		t.Fatalf("default-deny = %v, want rule table denial", err)
	}
}

func TestNetClientRedirectRevalidated(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jump" {
			http.Redirect(w, r, "http://127.0.0.1:1/evil", http.StatusFound)
			return
		}
		fmt.Fprintln(w, "ok")
	}))
	defer server.Close()
	var mu sync.Mutex
	var audits []NetAudit
	c := NewNetClient(NetClientConfig{
		Audit:       func(a NetAudit) { mu.Lock(); audits = append(audits, a); mu.Unlock() },
		Resolver:    fakeResolver{},
		DialContext: hijackDial(server),
	})
	// 首跳放行（公网伪装），重定向目标 loopback → 逐跳复核拦截。
	_, err := c.Do(context.Background(), &vshnet.Request{Method: "GET", URL: "http://example.com/jump", FollowRedirects: true})
	var denied *vshnet.AccessDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("redirect to loopback should be blocked: %v", err)
	}
}

func TestNetClientResponseCap(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat("x", 4096)))
	}))
	defer server.Close()
	c := NewNetClient(NetClientConfig{
		MaxResponseBytes: 1024,
		Resolver:         fakeResolver{},
		DialContext:      hijackDial(server),
	})
	_, err := c.Do(context.Background(), &vshnet.Request{Method: "GET", URL: "http://example.com/big"})
	var tooLarge *vshnet.ResponseTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("oversize = %v", err)
	}
}

func TestNetClientQuotaPrecheck(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "2048")
		w.Write(make([]byte, 2048))
	}))
	defer server.Close()
	quotaErr := errors.New("storage quota exceeded")
	c := NewNetClient(NetClientConfig{
		OnResponseSize: func(size int64) error {
			if size > 1024 {
				return quotaErr
			}
			return nil
		},
		Resolver:    fakeResolver{},
		DialContext: hijackDial(server),
	})
	_, err := c.Do(context.Background(), &vshnet.Request{Method: "GET", URL: "http://example.com/file"})
	if !errors.Is(err, quotaErr) {
		t.Fatalf("quota precheck = %v", err)
	}
}

func TestNetClientAuditFields(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "audited")
	}))
	defer server.Close()
	var audits []NetAudit
	c := NewNetClient(NetClientConfig{
		Audit:       func(a NetAudit) { audits = append(audits, a) },
		Resolver:    fakeResolver{},
		DialContext: hijackDial(server),
	})
	_, err := c.Do(context.Background(), &vshnet.Request{Method: "GET", URL: "http://example.com/ok"})
	if err != nil {
		t.Fatal(err)
	}
	if len(audits) != 1 {
		t.Fatalf("audits = %v", audits)
	}
	a := audits[0]
	if a.Status != 200 || a.Bytes == 0 || a.Blocked || a.URL != "http://example.com/ok" {
		t.Fatalf("audit fields incomplete: %+v", a)
	}
}

// TestNetClientProxyHonoredWhenEnabled：UseProxy 开启时请求拨向代理服务器
// （http 代理收到绝对 URI 请求行），审计记录代理地址；AllowPrivate 放行
// 环回代理（host 端配置）。
func TestNetClientProxyHonoredWhenEnabled(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var proxyURI string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		proxyURI = r.RequestURI
		mu.Unlock()
		fmt.Fprintln(w, "via-proxy")
	}))
	defer proxy.Close()

	var audits []NetAudit
	c := NewNetClient(NetClientConfig{
		UseProxy:     true,
		AllowPrivate: true, // host 端姿态；代理 127.0.0.1 是环回
		Audit:        func(a NetAudit) { audits = append(audits, a) },
	})
	resp, err := c.Do(context.Background(), &vshnet.Request{
		Method:   "GET",
		URL:      "http://example.com/ok",
		ProxyURL: proxy.URL,
	})
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	if got := strings.TrimSpace(string(resp.Body)); got != "via-proxy" {
		t.Fatalf("Body = %q, want via-proxy", got)
	}
	mu.Lock()
	uri := proxyURI
	mu.Unlock()
	if uri != "http://example.com/ok" {
		t.Fatalf("proxy RequestURI = %q, want absolute URI http://example.com/ok", uri)
	}
	if len(audits) != 1 || audits[0].Proxy != proxy.URL {
		t.Fatalf("audit proxy not recorded: %+v", audits)
	}
}

// TestNetClientProxyIgnoredWhenDisabled：默认关闭时代理设置被忽略，直连目标。
func TestNetClientProxyIgnoredWhenDisabled(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "backend")
	}))
	defer server.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("proxy server must not be used when UseProxy is off")
	}))
	defer proxy.Close()

	c := NewNetClient(NetClientConfig{
		Resolver:    fakeResolver{},
		DialContext: hijackDial(server),
	})
	resp, err := c.Do(context.Background(), &vshnet.Request{
		Method:   "GET",
		URL:      "http://example.com/ok",
		ProxyURL: proxy.URL,
	})
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	if got := strings.TrimSpace(string(resp.Body)); got != "backend" {
		t.Fatalf("Body = %q, want backend", got)
	}
}
