// Package host 是 AIC host agent 运行时（契约见 docs/reference/hosts-tools.md）：
// NATS 连接与认证、能力上报、心跳、请求分发、执行管理器装配。
//
// 物理 host 命令空间（vsh 引擎化）：exec 唯一执行动作（script 契约）——
// vsh 默认 registry + contrib 命令（jq/awk/html-to-markdown）+ 平台命令
// （commands/bg/grant/ssh/scp/sftp）由引擎 Registry 收口；技能包与 owner
// 手工服务经统一 command hub 登记为 vsh 根命令（无内置服务）；
// 原生命令按 exec_rules 首命中判定；
// 白名单外一律 127，不存在「未知命令透传」。审批只留 grant/nosandbox 两处
// 且全在发送前；pod 不重新分类审批，只在执行点看 rules。
package host

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/veypi/aic-pod/protocol"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/veypi/aic-pod/cfg"
	"github.com/veypi/aic-pod/libs/fsx"
	"github.com/veypi/aic-pod/libs/gitx"
	"github.com/veypi/aic-pod/libs/hostfs"
	"github.com/veypi/aic-pod/libs/indexer"
	"github.com/veypi/aic-pod/libs/sshx"
	"github.com/veypi/aic-pod/libs/walkrules"

	"github.com/veypi/aic-pod/libs/rtc"
	"github.com/veypi/vbox"
)

// Options 客户端配置。
type Options struct {
	Commands      map[string]cfg.CommandConfig
	CommandConfig map[string]cfg.CommandDefConfig
	Transfers     hostfs.TransferConfig
	Host          string         // 平台地址（如 https://ivec-ai.com，可带路径前缀），NATS 端点据此推断
	Key           string         // 静态设备凭证复合串；CLI/Docker 使用，与 Session 互斥
	Session       *SessionConfig // 原生客户端 Session Host 连接档案与动态 access token provider
	WorkDir       string         // exec/fs 缺省工作区（§2.1.1 workdir 缺省值），默认 /tmp
	IndexDisabled bool           // 关闭常驻索引（rg 每次实时走盘）；零值 = 启用
	IndexMaxBytes int64          // 内容索引预算（字节）；0 = 用内置默认，-1 = 只索引文件名
	// WalkRules 是目录遍历/索引的三条跳过规则（libs/walkrules）：隐藏目录、
	// 自定义忽略目录、规模限制。零值 = 用库内缺省。
	//
	// 同一份规则同时作用于 fsx 走查与常驻索引——两侧口径必须一致，否则
	// 索引候选集会漏掉走查会搜到的文件。
	WalkRules   walkrules.Config
	DeviceName  string        // 展示名称，默认 hostname
	DeviceType  string        // 客户端类型（cli/desktop/...），默认 cli
	Version     string        // 客户端版本号（va.b.c，§6.3 版本门禁）
	ExecTimeout time.Duration // 程序后台自有超时，默认 30m（§5.9）
	NoSandbox   bool          // 全局免沙箱（§5.10）：cfg.Options.NoSandbox 透传
	RTC         bool          // RTC 直连应答开关（cfg.Options.RTC）：关闭仍保留文件 proxy
	OnLog       func(format string, args ...any)
}

// configWatchState 持有统一 commands 配置热加载的停止句柄。
type configWatchState struct {
	mu          sync.Mutex
	watchCancel context.CancelFunc
}

type sshProcessRunner = sshx.ProcessRunner

// Client 是 host agent 客户端。
type Client struct {
	sessionRoot     string
	configWatch     configWatchState
	cmds            *commandHub
	commandPackages string // 测试可覆盖；生产默认 StateDir/packages
	packageMu       sync.RWMutex

	optsMu          sync.RWMutex
	opts            Options
	lifecycleMu     sync.Mutex // serializes Connect and Close
	closed          bool
	ncMu            sync.RWMutex
	nc              *nats.Conn
	heartbeatCancel context.CancelFunc
	heartbeatDone   chan struct{}
	kTool           string
	hostID          string
	uid             string
	credVer         uint64
	authToken       string // 凭证前 3 段 JWT（NATS CONNECT token / HTTP Bearer 上线形态；第 4 段 secret 不出设备）
	secret          string // 凭证第 4 段（HKDF 根：K_tool / RTC 票据）
	replay          *replayCache
	// auth 跟踪两类互斥事实（见 authTracker）：取 token 失败（平台不可达）与服务端
	// 拒凭证（凭证失效）。两者都表现为 NATS 鉴权失败，但只有后者该判死。
	auth    authTracker
	procs   *vbox.Manager                       // exec 子进程统一托管（§5.8/§5.9）
	perms   *permissionState                    // 唯一运行权限状态（FS/net/SSH/cmd 基表 + 会话临时授权）
	vsh     vshState                            // vsh 引擎装配态（script 执行，惰性构建）
	ssh     *sshx.Runner                        // 托管 ssh/scp/sftp
	git     *gitx.Runner                        // 托管 git 的 ssh 传输
	sshRun  sshProcessRunner                    // nil uses the managed native process runner
	gitRun  sshProcessRunner                    // nil uses the managed native process runner（managed git 传输）
	openRun func(context.Context, string) error // nil uses the OS native opener
	rtcMu   sync.RWMutex
	files   *hostfs.FS
	bytes   *hostfs.Bytes
	initErr error
	index   *indexer.Service
	rtcSvc  *rtc.Service // hosts_rtc/3 直连服务
	logf    func(string, ...any)
}

// defaultWorkDir 缺省工作区 = ~/aic（2026-09-28 拍板；历史缺省为系统临时
// 目录——临时目录语义随机器清理漂移，不适合作为默认工作区）。UserHomeDir
// 失败时退系统临时目录。
func defaultWorkDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "aic")
	}
	return os.TempDir()
}

// New 创建客户端（不连接）。
func New(opts Options) *Client {
	if opts.Session != nil {
		session := *opts.Session
		opts.Session = &session
	}
	if opts.DeviceType == "" {
		opts.DeviceType = "cli"
	}
	if opts.DeviceName == "" {
		opts.DeviceName, _ = os.Hostname()
	}
	if opts.WorkDir == "" {
		opts.WorkDir = defaultWorkDir()
	}
	// WorkDir 的反斜杠规范形归一由 protocol.ResolvePath 在路径运算层统一处理
	//（Windows 下 os.TempDir() 为反斜杠形，workdir 分支同样归一）。
	if opts.ExecTimeout <= 0 {
		opts.ExecTimeout = 30 * time.Minute
	}
	logf := opts.OnLog
	if logf == nil {
		logf = func(format string, args ...any) {
			fmt.Printf("[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
		}
	}
	procs := vbox.NewManager()
	procs.SetNoSandbox(opts.NoSandbox)
	procs.SetLogf(logf)
	// 唯一运行权限状态：启动参数（cfg.Global 授权字段 + work_dir）按域编译；
	// 单个配置域无效只使该域 fail-closed，不阻断连接或其他域。
	perms, err := newPermissionState(opts.WorkDir, cfg.Global)
	c := &Client{
		opts:   opts,
		replay: &replayCache{store: map[string]time.Time{}},
		procs:  procs,
		perms:  perms,
		logf:   logf,
	}
	// 常驻索引的根就是 work_dir（设备工作区）：用户不该为索引配路径——
	// 搜什么就在工作区里搜。索引只是 rg 的候选加速器，不影响结果。
	if !opts.IndexDisabled {
		if idx, err := indexer.New(indexer.Config{
			Roots:           []string{opts.WorkDir},
			MaxIndexedBytes: opts.IndexMaxBytes,
			Rules:           opts.WalkRules,
			Logf:            logf,
		}); err != nil {
			c.logf("index: initialization failed; rg remains real-time: %v", err)
		} else {
			c.index = idx
		}
	}

	if identity, err := identityFromOptions(opts); err == nil {
		c.installIdentity(identity)
	}
	// 会话区根 = {StateDir}/sessions：与 permissionState 会话便利根
	// 同路径（生产此前从不赋值 → sessionWorkDir 退 Temp 兜底，「会话区」分裂
	// 为两个概念；win 沙箱对会话根行 grantDirWrite 因目录从未存在而
	// fail-closed）。ensureSessionWorkDir 自此创建真实目录，两侧归一。
	if dir, err := cfg.StateDir(); err == nil {
		c.sessionRoot = filepath.Join(dir, "sessions")
	}
	if err != nil {
		c.initErr = err
	}
	if c.initErr == nil {
		c.initTools()
	}
	return c
}

// Connect 连接 NATS，发布 caps v2，订阅会话级 inbox，启动心跳。后台运行，即时返回。
func (c *Client) Connect() error {
	c.lifecycleMu.Lock()
	defer c.lifecycleMu.Unlock()
	return c.connect()
}

func (c *Client) connect() error {
	if c.closed {
		return fmt.Errorf("host client closed")
	}
	if nc := c.connection(); nc != nil && !nc.IsClosed() {
		return nil
	}
	c.closeConnection()
	if c.initErr != nil {
		return c.initErr
	}
	identity, err := identityFromOptions(c.options())
	if err != nil {
		return err
	}
	c.installIdentity(identity)
	// 初次连接前显式取一次 token，让 provider 配置错误直接返回给调用方；
	// NATS TokenHandler 自身仍会在每次连接/重连时重新取最新 token。
	if _, err := c.natsToken(context.Background()); err != nil {
		return fmt.Errorf("host authentication token: %w", err)
	}

	c.logf("starting aic-host v%s [%s/%s] (host=%s)", c.options().Version, c.options().DeviceType, c.options().DeviceName, c.hostID)

	natsURL := ResolveNATSURL(c.options().Host)
	opts := []nats.Option{
		nats.Name("aic-host-" + c.hostID),
		// 静态模式发送前三段 JWT；Session 模式每次连接/重连动态组装 s1. envelope。
		// 两种模式的 protocol secret 都留在本地，不进入 CONNECT。
		nats.TokenHandler(c.natsTokenHandler),
		nats.ReconnectWait(2 * time.Second),
		nats.MaxReconnects(-1),
		// 鉴权失败不因「同样错误两次」直接放弃重连：桌面 Session 的 token 由宿主进程
		// 动态提供，取不到 token 常是网络/平台不可达（暂时性），判死会让设备永远回不来。
		// 真失效与否由 authTracker 按「取 token 是否成功」判定（见 handleAuthRejection）。
		nats.IgnoreAuthErrorAbort(),
		nats.ErrorHandler(c.onAsyncError),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			c.logf("NATS reconnected, republishing caps")
			c.auth.resetRejects()
			c.publishCaps(nc)
			go c.syncClock()
			writeState(State{Connected: true, HostID: c.hostID, NATSURL: natsURL, Version: c.options().Version})
		}),
		nats.DisconnectErrHandler(func(nc *nats.Conn, err error) {
			c.logf("NATS disconnected: %v", err)
			if err == nil {
				return
			}
			if isAuthError(err) {
				c.handleAuthRejection(err.Error())
				return
			}
			writeState(State{Connected: false, HostID: c.hostID, NATSURL: natsURL, Version: c.options().Version,
				LastError: err.Error(), Retrying: true})
		}),
	}
	if strings.HasPrefix(natsURL, "ws") {
		if u, err := parseWSURL(natsURL); err == nil && u.proxyPath != "" {
			opts = append(opts, nats.ProxyPath(u.proxyPath))
			natsURL = u.base
			c.logf("ws proxy path: %s → %s", u.proxyPath, natsURL)
		}
	}

	// 链前对时：后续请求信封 deadline 换算以平台时间为基准
	c.syncClock()

	nc, err := nats.Connect(natsURL, opts...)
	if err != nil {
		return fmt.Errorf("nats connect: %w", err)
	}
	c.logf("connected to NATS: %s", natsURL)

	c.publishCaps(nc)

	inbox, err := protocol.HostInboxSubject(c.uid, c.hostID)
	if err != nil {
		nc.Close()
		return err
	}
	// 每个请求独立 goroutine：避免 handler 阻塞造成 head-of-line 阻塞
	if _, err := nc.Subscribe(inbox, func(msg *nats.Msg) { go c.handleMsg(msg) }); err != nil {
		nc.Close()
		return fmt.Errorf("subscribe: %w", err)
	}
	c.logf("listening on %s", inbox)

	c.installConnection(nc)

	if c.options().RTC {
		if err := c.startRTC(); err != nil {
			c.logf("rtc disabled: %v", err)
		}
	}
	c.publishCaps(nc)
	writeState(State{Connected: true, HostID: c.hostID, NATSURL: natsURL, Version: c.options().Version})
	return nil
}

// Close 优雅关闭：关闭 RTC 服务 → 取消订阅 → 断开 NATS。
func (c *Client) Close() error {
	c.lifecycleMu.Lock()
	defer c.lifecycleMu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	c.closeConnection()
	c.configWatch.mu.Lock()
	watchCancel := c.configWatch.watchCancel
	c.configWatch.mu.Unlock()
	if watchCancel != nil {
		watchCancel()
	}
	shutdown, cancelRuns := context.WithTimeout(context.Background(), 5*time.Second)
	_ = c.procs.Close(shutdown)
	cancelRuns()
	if c.files != nil {
		_ = c.files.Close()
	}
	if c.bytes != nil {
		_ = c.bytes.Close()
	}
	if c.index != nil {
		_ = c.index.Close()
	}
	if c.cmds != nil {
		c.cmds.close()
	}
	c.stopRTC()
	return nil
}

// ---- RTC 直连应答（2026-09-10，libs/rtc） ----

// startRTC 启动 RTC 应答服务：信令出向发布到 RtcOutSubject（natsauth host JWT
// pub allow 已放行），设备命令使用独立签名票据（验签材料 = 设备凭据派生
// direct key；认证租约由 peer 自持）。幂等（重连不重复启动——UDP mux 与
// PeerConnection 生命周期独立于 NATS 连接）。
func (c *Client) startRTC() error {
	c.rtcMu.Lock()
	defer c.rtcMu.Unlock()
	if c.rtcSvc != nil {
		return nil
	}
	key, err := protocol.RtcDirectKey(c.secret, c.hostID)
	if err != nil {
		return err
	}
	svc, err := rtc.New(c.newRTCConfig(key))
	if err != nil {
		return err
	}
	c.rtcSvc = svc
	return nil
}

// newRTCConfig 装配 RTC 应答服务配置（抽出以便锁定关键接线）。
func (c *Client) newRTCConfig(key []byte) rtc.Config {
	return rtc.Config{
		HostID:            c.hostID,
		UserID:            c.uid,
		CredentialVersion: c.credVer,
		Key:               key,
		// 票据时效校验用平台校准时钟（旧 hostauth.Access 即接 clockNow）：
		// 宿主机系统时钟可能显著偏离平台（win 实测落后 70s），用原始
		// time.Now 会把刚签发的票据判为「未生效/过期」。
		Now:        clockNow,
		Dispatch:   c.HandleTool,
		Disconnect: c.DisconnectTools,
		Streams:    c.streamResolver,
		Send: func(sig *protocol.RtcSignal) {
			nc := c.connection()
			if nc == nil {
				return
			}
			subj, err := protocol.RtcOutSubject(c.uid, c.hostID, c.credVer)
			if err != nil {
				return
			}
			data, _ := json.Marshal(sig)
			nc.Publish(subj, data)
		},
		Logf: c.logf,
	}
}

// handleRTCSignal 处理一条 rtc.in 信令（dispatch.go handleMsg 路由过来）。
func (c *Client) handleRTCSignal(data []byte) {
	c.rtcMu.RLock()
	svc := c.rtcSvc
	c.rtcMu.RUnlock()
	if svc == nil {
		return
	}
	var sig protocol.RtcSignal
	if err := json.Unmarshal(data, &sig); err != nil {
		return
	}
	svc.HandleSignal(&sig)
}

// ---- caps v2 上报（§6.3） ----

// buildCaps 声明原生执行与文件传输能力；MCP 服务只是 exec 内的命令。
func (c *Client) buildCaps() *protocol.Caps {
	hostname, _ := os.Hostname()
	actions := append([]string(nil), fsx.FSActions...)
	return &protocol.Caps{
		HostID:        c.hostID,
		CredentialVer: c.credVer,
		AgentVersion:  c.options().Version,
		DeviceType:    c.options().DeviceType,
		Hostname:      hostname,
		DeviceInfo:    deviceInfo(),
		Mgmt:          c.buildMgmt(),
		ToolProtocols: []string{protocol.NatsProtocol, protocol.RtcProtocol},
		FS:            protocol.FSCaps{Actions: &actions},
	}
}

// buildMgmt advertises only the live generic transport, never a management code.
func (c *Client) buildMgmt() *protocol.MgmtCaps {
	c.rtcMu.RLock()
	defer c.rtcMu.RUnlock()
	if c.files == nil {
		return nil
	}
	m := &protocol.MgmtCaps{Transports: map[string]protocol.TransportCaps{"proxy": {Enabled: true, Protocol: protocol.NatsProtocol, Commands: []string{"fs"}}}}
	if c.rtcSvc != nil {
		commands := []string{"fs", "exec"}

		m.Transports["rtc"] = protocol.TransportCaps{Enabled: true, Protocol: protocol.RtcProtocol, Commands: commands}
	}
	return m
}
func (c *Client) stopRTC() {
	c.rtcMu.Lock()
	svc := c.rtcSvc
	c.rtcSvc = nil
	c.rtcMu.Unlock()
	if svc != nil {
		svc.Close()
	}
}

func (c *Client) publishCaps(nc *nats.Conn) {
	subj, err := protocol.CapsSubject(c.uid, c.hostID, c.credVer)
	if err != nil {
		c.logf("caps subject: %v", err)
		return
	}
	data, _ := json.Marshal(c.buildCaps())
	nc.Publish(subj, data)
	c.logf("caps published to %s", subj)
}

func (c *Client) connection() *nats.Conn {
	c.ncMu.RLock()
	defer c.ncMu.RUnlock()
	return c.nc
}

// Lifecycle callers are serialized. Each heartbeat owns one immutable NATS
// connection and must exit before a replacement is installed.
func (c *Client) installConnection(nc *nats.Conn) {
	c.closeConnection()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.ncMu.Lock()
	c.nc, c.heartbeatCancel, c.heartbeatDone = nc, cancel, done
	c.ncMu.Unlock()
	go func() { defer close(done); c.heartbeatLoop(ctx, nc) }()
}

func (c *Client) closeConnection() {
	c.ncMu.Lock()
	nc, cancel, done := c.nc, c.heartbeatCancel, c.heartbeatDone
	c.nc, c.heartbeatCancel, c.heartbeatDone = nil, nil, nil
	c.ncMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if nc != nil {
		nc.Close()
	}
	if done != nil {
		<-done
	}
}

func (c *Client) heartbeatLoop(ctx context.Context, nc *nats.Conn) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	syncTicker := time.NewTicker(clockSyncInterval)
	defer syncTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-syncTicker.C:
			c.syncClock()
			continue
		case <-ticker.C:
		}
		if nc.IsClosed() {
			return
		}
		subj, err := protocol.PresenceSubject(c.uid, c.hostID, c.credVer)
		if err != nil {
			continue
		}
		presence := map[string]any{
			"host_id":        c.hostID,
			"credential_ver": c.credVer,
			"running":        1,
			"sent_at":        clockNow().UTC().Format(time.RFC3339),
		}
		data, _ := json.Marshal(presence)
		nc.Publish(subj, data)
	}
}

// authRejectLimit 是「连续拿着有效 token 仍被服务端拒绝」多少次后判定凭证真失效。
// 一次拒绝可能只是平台侧临时故障（auth callout 落库失败等），几次都拒绝才是吊销。
const authRejectLimit = 3

// authRejectWindow 是判死前必须跨越的最短时间：平台侧几十秒的临时鉴权故障
// 不应把一台健康设备打死（网络恢复后它本可自动重连）。
const authRejectWindow = 15 * time.Second

// authTracker 跟踪 CONNECT token 的获取结果与服务端鉴权拒绝次数。
//
// 平台不可达时 provider 取不到 token，服务端会以「鉴权失败」拒绝 CONNECT ——
// 那是取 token 失败的后果，不是凭证被吊销。两者不区分，一次断网就会把设备打死：
// nats.go 连续两次同样的鉴权失败即放弃重连，设备再也回不来（2026-11-28 断网实测）。
type authTracker struct {
	mu       sync.Mutex
	tokenOK  bool      // 最近一次取 token 是否成功
	tokenErr error     // 最近一次取 token 的失败原因
	rejects  int       // 连续「带了有效 token 仍被拒」次数
	firstAt  time.Time // 首次被拒的时刻（判死窗口起点）
}

// noteTokenOK 记录一次成功取 token。
func (t *authTracker) noteTokenOK() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.tokenOK = true
	t.tokenErr = nil
}

// noteTokenError 记录一次取 token 失败（网络/平台不可达/宿主未就绪）。
func (t *authTracker) noteTokenError(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.tokenOK = false
	t.tokenErr = err
}

// resetRejects 清零拒绝计数（连接成功后）。
func (t *authTracker) resetRejects() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rejects = 0
	t.firstAt = time.Time{}
}

// classify 判定一次鉴权拒绝的性质。
//
// transient=true：根因是我们没取到 token（网络/平台不可达），可自愈 ——
// 不计入拒绝次数，保持重连，网络恢复后自动接回。
// transient=false：我们确实提交了有效 token 仍被拒；连续 strikes 次且跨越
// authRejectWindow 后才判死（fatal=true）。
func (t *authTracker) classify(now time.Time) (transient bool, reason string, strikes int, fatal bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.tokenOK {
		t.rejects = 0
		t.firstAt = time.Time{}
		cause := "token unavailable"
		if t.tokenErr != nil {
			cause = t.tokenErr.Error()
		}
		return true, cause, 0, false
	}
	t.rejects++
	if t.firstAt.IsZero() {
		t.firstAt = now
	}
	strikes = t.rejects
	fatal = strikes >= authRejectLimit && now.Sub(t.firstAt) >= authRejectWindow
	return false, fmt.Sprintf("credential rejected by platform (%d/%d)", strikes, authRejectLimit), strikes, fatal
}

// handleAuthRejection 处理服务端对 CONNECT 的鉴权拒绝。
//
// 两种根因，两种处置（2026-11-28 断网实测）：
//   - transient：我们自己没取到 token（网络/平台不可达）——服务端拒的是「没带凭证」，
//     不是凭证被吊销。不判死：保持重连，网络恢复后自动接回。
//   - genuine：我们确实提交了有效 token 仍被拒——连续多次且跨过时间窗才判死
//     （平台侧几十秒的临时故障不该打死一台健康设备）。
func (c *Client) handleAuthRejection(reason string) {
	transient, detail, strikes, fatal := c.auth.classify(time.Now())
	natsURL := ResolveNATSURL(c.options().Host)
	if transient {
		c.logf("NATS auth rejected but token unavailable (%s) — transient, keeping reconnect: %s", detail, reason)
		writeState(State{Connected: false, HostID: c.hostID, NATSURL: natsURL, Version: c.options().Version,
			LastError: "平台不可达或凭证获取失败，正在重试连接：" + detail, Retrying: true})
		return
	}
	if !fatal {
		c.logf("NATS auth rejected: %s — retrying (%d/%d)", detail, strikes, authRejectLimit)
		writeState(State{Connected: false, HostID: c.hostID, NATSURL: natsURL, Version: c.options().Version,
			LastError: "凭证被平台拒绝，正在重试：" + detail, Retrying: true})
		return
	}
	message := "authentication failed — credential expired or revoked (obtain a new credential and restart)"
	if c.options().Session != nil {
		message = "session authentication failed — sign in again or ensure the host to refresh its connection profile"
	}
	c.logf("FATAL: %s", message)
	writeState(State{Connected: false, HostID: c.hostID, NATSURL: natsURL, Version: c.options().Version, LastError: message})
	go func() {
		c.lifecycleMu.Lock()
		defer c.lifecycleMu.Unlock()
		c.stopRTC()
		c.closeConnection()
	}()
}

// onAsyncError 是 nats.go 的异步错误回调。鉴权失败在这里以 ErrAuthorization 等
// 形式出现（CONNECT 被拒时先经 processAuthError，再推到本回调）。
func (c *Client) onAsyncError(nc *nats.Conn, sub *nats.Subscription, err error) {
	if err == nil {
		return
	}
	if isAuthError(err) {
		c.handleAuthRejection(err.Error())
		return
	}
	c.logf("NATS async error: %v", err)
}

func isAuthError(err error) bool {
	// 正常关闭（nc.Close()）时 DisconnectErrHandler 的 err 为 nil，直接判否。
	if err == nil {
		return false
	}
	// nats.go 报 "Authentication Violation"/"Authorization Violation"（首字母大写），
	// 统一小写后匹配，避免致命认证分支永不命中。
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "authentication") || strings.Contains(s, "authorization")
}

func (c *Client) options() Options { c.optsMu.RLock(); defer c.optsMu.RUnlock(); return c.opts }
