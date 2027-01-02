package execution

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/veypi/vbox"
	vshnet "github.com/veypi/vsh/network"
)

// NetClient 默认值（重定向上限/超时）。响应体大小上限不是默认值，而是引入方的
// 配置项：MaxResponseBytes <= 0 = 不限制（设备端默认），cloud 侧显式设 64 MiB。
const (
	DefaultNetMaxRedirects = 10
	DefaultNetTimeout      = 10 * time.Minute
)

// NetAudit 网络审计记录（URL/状态/大小/耗时——验收 5）。
type NetAudit struct {
	Method   string
	URL      string // 最终请求 URL（重定向后）
	Status   int    // HTTP 状态码；未发出 = 0
	Bytes    int64  // 响应体字节数
	Duration time.Duration
	Blocked  bool   // 被策略/私网阻断
	Reason   string // 阻断/错误原因
	Proxy    string // 实际使用的代理 URL；空 = 直连
}

// NetClientConfig cloud NetClient 装配（唯一网络权威；网络不触发审批）。
type NetClientConfig struct {
	// Rules NetRuleSet 快照源（default open + grant net 动态行）；ctx 携带
	// Exec 注入的会话键（SessionFromContext）——快照按 sid 取，temp grant
	// 会话隔离。nil = 全开放。
	Rules func(ctx context.Context) vbox.NetRuleSet
	// Audit 每次请求结束（含阻断）回调；nil = 不审计。
	Audit func(NetAudit)
	// OnResponseSize 下载配额预检（cloudenv.go:116 Fetcher 迁移）：响应
	// Content-Length > 0 时读体前调用；返回非 nil 即断流。nil = 不预检
	//（写盘路径仍由 FS backing 的 QuotaFS 逐块闸门兜底——curl -o 不绕配额）。
	OnResponseSize func(size int64) error
	MaxRedirects   int           // ≤0 = DefaultNetMaxRedirects
	Timeout        time.Duration // ≤0 = DefaultNetTimeout（req.Timeout 优先）
	// MaxResponseBytes > 0 = 单个响应体字节上限；≤0 = 不限制。流式（req.Sink）
	// 与内存两条路同口径：流式路径超限即中止（已写部分保留给调用方处理）。
	MaxResponseBytes int64
	// AllowPrivate 放行私网/环回目标（host 端 LAN 访问是合法场景——2.4.3：
	// 私网阻断仅 cloud SSRF 防护；host 网络策略全走 Rules 表）。默认 false=阻断。
	AllowPrivate bool
	// UseProxy 允许请求经代理（req.ProxyURL，curl 由 -x/会话环境变量解析）。
	// 默认 false = 忽略。cloud 必须 false：代理使 dial 目标变为代理服务器，
	// 绕过私网阻断（SSRF 防护失效）；host 端 AllowPrivate 已放行，可开启。
	UseProxy bool
	// Platform 支持 curl /xxx 平台相对 URL、按路径注入身份及可选进程内派发。
	Platform *PlatformHTTPConfig
	// DialContext/Resolver 测试注入；nil = 系统默认。传入的 addr 始终是
	// 已通过 ssrfBlockedIP 校验的 IP 字面量:port（不会回传域名二次解析）。
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
	Resolver    interface {
		LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
	}
}

// NetClient 实现 vsh network.Client：NetRuleSet 门 + 私网阻断 + 重定向逐跳
// 复核 + 响应上限 + 审计。
type NetClient struct {
	cfg NetClientConfig
}

func NewNetClient(cfg NetClientConfig) *NetClient {
	if cfg.MaxRedirects <= 0 {
		cfg.MaxRedirects = DefaultNetMaxRedirects
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultNetTimeout
	}
	if cfg.MaxResponseBytes < 0 {
		cfg.MaxResponseBytes = 0 // 负值与 0 同义：不限制
	}
	return &NetClient{cfg: cfg}
}

// Do 执行一次 HTTP 请求（含手动重定向循环——每跳重新过门，防重定向逃逸）。
func (c *NetClient) Do(ctx context.Context, req *vshnet.Request) (*vshnet.Response, error) {
	start := time.Now()
	audit := NetAudit{Method: req.Method, URL: req.URL}
	defer func() { audit.Duration = time.Since(start) }()

	current, err := c.resolvePlatformURL(req.URL)
	if err != nil {
		audit.Reason = err.Error()
		c.emit(audit)
		return nil, err
	}
	audit.URL = current
	body := req.Body
	for hop := 0; ; hop++ {
		audit.Proxy = ""
		if c.cfg.UseProxy && !c.isPlatformURL(current) {
			audit.Proxy = req.ProxyURL
		}
		if !c.isInternalPlatformURL(current) {
			if err := c.checkTarget(ctx, current); err != nil {
				audit.Blocked = true
				audit.Reason = err.Error()
				c.emit(audit)
				return nil, err
			}
		}
		resp, cancel, err := c.round(ctx, req, current, body)
		if err != nil {
			audit.Reason = err.Error()
			c.emit(audit)
			return nil, err
		}
		audit.Status = resp.StatusCode
		audit.URL = current
		if !isRedirectStatus(resp.StatusCode) || !req.FollowRedirects {
			data, streamed, written, rerr := c.deliverBody(req, resp)
			_ = resp.Body.Close()
			cancel()
			if rerr != nil {
				audit.Reason = rerr.Error()
				c.emit(audit)
				return nil, rerr
			}
			audit.Bytes = written
			if !streamed {
				audit.Bytes = int64(len(data))
			}
			c.emit(audit)
			return &vshnet.Response{
				StatusCode:   resp.StatusCode,
				Status:       resp.Status,
				Headers:      flattenHeaders(resp.Header),
				Body:         data,
				URL:          current,
				Streamed:     streamed,
				BytesWritten: written,
			}, nil
		}
		loc := resp.Header.Get("Location")
		_ = resp.Body.Close()
		cancel()
		if loc == "" || hop >= c.cfg.MaxRedirects {
			audit.Reason = "too many redirects"
			c.emit(audit)
			return nil, &vshnet.TooManyRedirectsError{MaxRedirects: c.cfg.MaxRedirects}
		}
		next, err := resolveRedirect(current, loc)
		if err != nil {
			audit.Reason = err.Error()
			c.emit(audit)
			return nil, err
		}
		// 303 或 301/302 的 POST → GET（与 net/http 语义对齐）。
		if resp.StatusCode == http.StatusSeeOther ||
			((resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound) &&
				req.Method != http.MethodGet && req.Method != http.MethodHead) {
			req = cloneRequest(req, http.MethodGet, nil)
			body = nil
		}
		current = next
	}
}

// round 发单跳请求（禁用 net/http 自带重定向——重定向由 Do 逐跳复核）。
// 返回的 cancel 必须在响应体读完并关闭后调用（ctx 一取消，http.Transport
// 立即中断体读——此前 defer cancel() 在 Do 返回即触发，大于 transport 首包
// 缓冲的响应（~16KB 以上）全部读体失败 context canceled，2026-09-30 实测）。
func (c *NetClient) round(ctx context.Context, req *vshnet.Request, rawURL string, body []byte) (*http.Response, context.CancelFunc, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = c.cfg.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)

	transport := &http.Transport{
		// 私网阻断双保险 + 防 DNS rebinding：连接阶段自行解析、逐个校验
		// 全部目标 IP，并直接向已验证的 IP 字面量拨号（不回传域名二次解析）。
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return c.dialChecked(ctx, network, addr, rawURL)
		},
	}
	if c.cfg.UseProxy && req.ProxyURL != "" && !c.isPlatformURL(rawURL) {
		// 走代理时 dial 目标变为代理服务器本身（其上私网/环回检查仍生效）；
		// 目标 host 的规则表复核不受影响（checkTarget 按原始 URL 逐跳过门）。
		proxyURL, perr := vshnet.ParseProxyURL(req.ProxyURL)
		if perr != nil {
			cancel()
			return nil, nil, perr
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	if req.Insecure {
		// curl -k/--insecure：只关证书校验，不碰私网阻断与规则表门。
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	}
	hreq, err := http.NewRequestWithContext(ctx, method, rawURL, rdr)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	for k, v := range req.Headers {
		hreq.Header.Set(k, v)
	}
	if c.shouldInjectPlatformAuth(rawURL) && c.cfg.Platform.Inject != nil {
		if err := c.cfg.Platform.Inject(ctx, hreq); err != nil {
			cancel()
			return nil, nil, fmt.Errorf("inject platform identity: %w", err)
		}
	}
	if c.isInternalPlatformURL(rawURL) {
		recorder := httptest.NewRecorder()
		c.cfg.Platform.Handler.ServeHTTP(recorder, hreq)
		return recorder.Result(), cancel, nil
	}
	resp, err := client.Do(hreq)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return resp, cancel, nil
}

// checkTarget 规则表门 + 私网阻断（初始 URL 与每次重定向目标均过此门）。
func (c *NetClient) checkTarget(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return &vshnet.AccessDeniedError{URL: rawURL, Reason: "invalid url"}
	}
	host := vbox.NormalizeHost(u.Hostname())
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	// 规则表（首命中生效；default open——grant net 动态行插表头）。
	if c.cfg.Rules != nil {
		if !c.cfg.Rules(ctx).Match(net.JoinHostPort(host, port)) {
			return &vshnet.AccessDeniedError{URL: rawURL, Reason: "denied by net rule table (to access it, run \"grant net " + net.JoinHostPort(host, port) + "\")"}
		}
	}
	// 私网阻断（显式清单：RFC1918 + loopback + link-local 169.254.0.0/16——
	// 含云 metadata 169.254.169.254，SSRF 首选目标）；host 端 AllowPrivate 放行。
	if c.cfg.AllowPrivate {
		return nil
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ssrfBlockedIP(ip) {
			return &vshnet.AccessDeniedError{URL: rawURL, Reason: "loopback/private/link-local address blocked"}
		}
		return nil
	}
	resolver := c.cfg.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	ips, err := resolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("cannot resolve %s", host)
	}
	for _, ipa := range ips {
		if addr, ok := netip.AddrFromSlice(ipa.IP); ok && ssrfBlockedIP(addr) {
			return &vshnet.AccessDeniedError{URL: rawURL, Reason: host + " resolves to a disallowed address (loopback/private/link-local)"}
		}
	}
	return nil
}

// deliverBody 投递响应体：先做下载配额预检，再按 req.Sink 分两条路——流式
// （边收边写，内存占用与响应体大小无关；-o 下载走这条）或内存整体读。
func (c *NetClient) deliverBody(req *vshnet.Request, resp *http.Response) (data []byte, streamed bool, written int64, err error) {
	if resp.ContentLength > 0 && c.cfg.OnResponseSize != nil {
		if err := c.cfg.OnResponseSize(resp.ContentLength); err != nil {
			return nil, false, 0, err
		}
	}
	if req.Sink != nil {
		if req.OnResponse != nil {
			req.OnResponse(resp.StatusCode, resp.Status, flattenHeaders(resp.Header))
		}
		n, serr := vshnet.CopyResponseBody(req.Sink, resp.Body, c.cfg.MaxResponseBytes, resp.ContentLength)
		if serr != nil {
			return nil, true, n, serr
		}
		return nil, true, n, nil
	}
	var reader io.Reader = resp.Body
	if c.cfg.MaxResponseBytes > 0 {
		reader = io.LimitReader(resp.Body, c.cfg.MaxResponseBytes+1)
	}
	data, err = io.ReadAll(reader)
	if err != nil {
		return nil, false, 0, err
	}
	if c.cfg.MaxResponseBytes > 0 && int64(len(data)) > c.cfg.MaxResponseBytes {
		return nil, false, 0, &vshnet.ResponseTooLargeError{MaxBytes: c.cfg.MaxResponseBytes}
	}
	return data, false, 0, nil
}

func (c *NetClient) emit(a NetAudit) {
	if c.cfg.Audit != nil {
		c.cfg.Audit(a)
	}
}

// dialChecked 在非 AllowPrivate（cloud）模式下完成解析、SSRF 判定与按已验证
// IP 拨号，消除 checkTarget 与 Dialer 各自解析域名之间的 TOCTOU 窗口。
func (c *NetClient) dialChecked(ctx context.Context, network, addr, rawURL string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if c.cfg.AllowPrivate {
		return c.dialDirect(ctx, network, addr)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ssrfBlockedIP(ip) {
			return nil, &vshnet.AccessDeniedError{URL: rawURL, Reason: "dial to loopback/private/link-local address blocked"}
		}
		var dialCtx context.Context
		var cancel context.CancelFunc
		dialCtx, cancel = context.WithTimeout(ctx, dialPerIPTimeout)
		defer cancel()
		return c.dialDirect(dialCtx, network, addr)
	}
	resolver := c.cfg.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	ips, err := resolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("cannot resolve %s", host)
	}
	verified := make([]string, 0, len(ips))
	for _, ipa := range ips {
		a, ok := netip.AddrFromSlice(ipa.IP)
		if !ok {
			return nil, &vshnet.AccessDeniedError{URL: rawURL, Reason: host + " returned invalid IP address"}
		}
		a = a.Unmap()
		if ssrfBlockedIP(a) {
			return nil, &vshnet.AccessDeniedError{URL: rawURL, Reason: host + " resolves to a disallowed address (loopback/private/link-local)"}
		}
		verified = append(verified, a.String())
	}
	return c.dialVerifiedRace(ctx, network, port, verified, rawURL)
}

// 多 IP 有界竞速参数：首 IP 黑洞（SYN DROP）时不再串行阻塞到父 ctx 超时。
const (
	dialMaxInFlight    = 4
	dialPerIPTimeout   = 5 * time.Second
	dialOverallTimeout = 15 * time.Second
)

type dialAttemptResult struct {
	conn net.Conn
	err  error
}

// dialVerifiedRace 对已校验的 IP 字面量做滑动窗口（最多 dialMaxInFlight 个并发）
// 拨号竞速：每 IP 独立 5s 超时，整体预算不超过父 ctx deadline 与 15s。首个成功
// 立即取消其余尝试并返回；所有迟到/未返回的连接由后台回收协程关闭，不泄漏。
func (c *NetClient) dialVerifiedRace(ctx context.Context, network, port string, ips []string, rawURL string) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, dialOverallTimeout)
	results := make(chan dialAttemptResult, len(ips)) // 缓冲容量 = 任务上限，发送方永不阻塞
	var lastErr error
	launched, finished, next := 0, 0, 0

	finishRemaining := func() {
		cancel()
		if remaining := launched - finished; remaining > 0 {
			go func(n int) {
				for i := 0; i < n; i++ {
					if r := <-results; r.conn != nil {
						_ = r.conn.Close()
					}
				}
			}(remaining)
		}
	}
	launch := func() {
		addr := net.JoinHostPort(ips[next], port)
		next++
		launched++
		go func() {
			attemptCtx, acancel := context.WithTimeout(dialCtx, dialPerIPTimeout)
			conn, err := c.dialDirect(attemptCtx, network, addr)
			acancel()
			results <- dialAttemptResult{conn: conn, err: err}
		}()
	}

	for next < len(ips) || finished < launched {
		for next < len(ips) && launched-finished < dialMaxInFlight && dialCtx.Err() == nil {
			launch()
		}
		if dialCtx.Err() != nil {
			finishRemaining()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if lastErr == nil {
				lastErr = dialCtx.Err()
			}
			return nil, lastErr
		}
		select {
		case <-ctx.Done():
			finishRemaining()
			return nil, ctx.Err()
		case res := <-results:
			finished++
			if res.err == nil {
				finishRemaining()
				return res.conn, nil
			}
			lastErr = res.err
		}
	}
	cancel()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if lastErr == nil {
		lastErr = &vshnet.AccessDeniedError{URL: rawURL, Reason: "no dialable address"}
	}
	return nil, lastErr
}

func (c *NetClient) dialDirect(ctx context.Context, network, addr string) (net.Conn, error) {
	if c.cfg.DialContext != nil {
		return c.cfg.DialContext(ctx, network, addr)
	}
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

// cgnatPrefix 是 RFC 6598 共享地址空间（100.64.0.0/10）——Tailscale/Headscale
// 等 overlay 内网常用段，不属于 Go IsPrivate 的 RFC1918/ULA 范围，必须显式阻断。
var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// ssrfBlockedIP 私网阻断判定（loopback/RFC1918/CGNAT/ULA/link-local/unspecified/multicast）。
func ssrfBlockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || cgnatPrefix.Contains(ip) ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

func resolveRedirect(currentURL, location string) (string, error) {
	base, err := url.Parse(currentURL)
	if err != nil {
		return "", err
	}
	ref, err := url.Parse(location)
	if err != nil {
		return "", err
	}
	return base.ResolveReference(ref).String(), nil
}

func cloneRequest(req *vshnet.Request, method string, body []byte) *vshnet.Request {
	out := *req
	out.Method = method
	out.Body = body
	return &out
}

func flattenHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, vs := range h {
		out[k] = strings.Join(vs, ", ")
	}
	return out
}

var _ vshnet.Client = (*NetClient)(nil)
