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
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"github.com/veypi/aic-pod/core/protocol"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/exec/fsx"
	"github.com/veypi/aic-pod/exec/gitx"
	"github.com/veypi/aic-pod/exec/hostfs"
	"github.com/veypi/aic-pod/exec/sshx"
	"github.com/veypi/aic-pod/exec/walkrules"

	"github.com/veypi/aic-pod/exec/rtc"
	"github.com/veypi/vbox"
)

// Options 客户端配置。
type Options struct {
	Commands         map[string]cfg.CommandConfig
	CommandConfig    map[string]cfg.CommandDefConfig
	Transfers        hostfs.TransferConfig
	Host             string           // 平台地址（如 https://ivec-ai.com，可带路径前缀），NATS 端点据此推断
	Key              string           // 静态设备凭证复合串 <36位host_id>.<四段credential>（Session 非空时忽略）
	Session          *SessionAuth     // 可选登录会话模式：Cookie/登录 token 换票据直连，免静态 Key 与 HMAC
	UICommandHandler UICommandHandler // 可选界面命令处理器（`ui` 根命令转发目标）
	WorkDir          string           // exec/fs 缺省工作区（§2.1.1 workdir 缺省值），默认 /tmp
	// WalkRules 是目录遍历的三条跳过规则：隐藏目录、自定义忽略目录、
	// 规模限制。零值 = 用库内缺省。
	WalkRules   walkrules.Config
	DeviceName  string        // 展示名称，默认 hostname
	DeviceType  string        // 客户端类型（cli/desktop/...），默认 cli
	Version     string        // 客户端版本号（va.b.c，§6.3 版本门禁）
	ExecTimeout time.Duration // 程序后台自有超时，默认 30m（§5.9）
	NoSandbox   bool          // 全局免沙箱（§5.10）：cfg.Options.NoSandbox 透传
	RTC         bool          // RTC 直连应答开关（cfg.Options.RTC）：关闭仍保留文件 proxy
	// NearbyRelay 是可选的附属设备近场转发器。nil 时明确拒绝中继请求，绝不落到本机执行。
	NearbyRelay NearbyRelayHandler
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
	protocolBlocked bool // 协议版本低于服务端最低要求，终态拒绝重连（需升级客户端后重启）
	ncMu            sync.RWMutex
	nc              *nats.Conn
	heartbeatCancel context.CancelFunc
	heartbeatDone   chan struct{}
	kTool           string
	hostID          string
	uid             string
	credVer         uint64
	authToken       string // 静态模式凭证前 3 段 JWT；会话模式由 natsTokenFn 动态提供
	secret          string // 仅静态 Key：凭证第 4 段（HKDF 根 K_tool）
	allowUnsigned   bool   // 会话模式 true：tools.req 走平台专属 ACL 免 HMAC；零值 false 默认强制验签
	natsTokenFn     func(context.Context) (string, error)
	bearerFn        TokenProvider
	rtcPubKey       []byte // 当前 rtcSvc 使用的平台验签公钥（rtcMu 守卫）
	rtcEpoch        uint64 // stopRTC 递增；startRTC 锁外拉公钥后据此丢弃过期结果（rtcMu 守卫）
	rtcConnsMu      sync.Mutex
	rtcConns        map[string]remoteToolConn
	rtcOpening      map[string]*pendingRemoteConn
	uiMu            sync.RWMutex
	uiHandler       UICommandHandler
	bridgeMu        sync.Mutex
	bridgeSubs      map[string]bridgeSubEntry
	bridgeOwner     string // 当前桥订阅归属的工作区页面代次（新 owner 订阅时接管清理旧代次）
	replay          *replayCache
	// auth 跟踪服务端拒凭证的连续次数与时间窗（见 authTracker）：
	// 平台侧几十秒的临时鉴权故障不该打死一台健康设备。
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
	rtcSvc  *rtc.Service // RTC 直连服务
	logf    func(string, ...any)
	// walkPolicy 是进程内递归走查的闸门（fs rg 与 exec 共用）。
	walkPolicy *fsx.WalkPolicy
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
		opts:       opts,
		replay:     &replayCache{store: map[string]time.Time{}},
		procs:      procs,
		perms:      perms,
		logf:       logf,
		walkPolicy: newWalkPolicy(),
		uiHandler:  opts.UICommandHandler,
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
	if c.protocolBlocked {
		return fmt.Errorf("client protocol version below server minimum; upgrade client required")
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

	c.logf("starting aic-host v%s [%s/%s] (host=%s)", c.options().Version, c.options().DeviceType, c.options().DeviceName, c.hostID)

	natsURL := ResolveNATSURL(c.options().Host)
	opts := []nats.Option{
		nats.Name(protocol.ConnectClientName(c.hostID)),
		// 静态凭证发送前三段 JWT；protocol secret（第 4 段）留在本地，不进入 CONNECT。
		nats.TokenHandler(c.natsTokenHandler),
		nats.ReconnectWait(2 * time.Second),
		nats.MaxReconnects(-1),
		// 鉴权失败不因「同样错误两次」直接放弃重连：连续多次且跨过时间窗才判死
		// （见 handleAuthRejection），平台侧临时故障不该让设备永远回不来。
		nats.IgnoreAuthErrorAbort(),
		nats.ErrorHandler(c.onAsyncError),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			c.logf("NATS reconnected, republishing caps")
			c.auth.resetRejects()
			c.publishCaps(nc)
			go c.syncClock()
			go c.refreshRTCOnReconnect()
			writeState(State{Connected: true, HostID: c.hostID, NATSURL: natsURL, Version: c.options().Version})
			emitBridgeEvent(BridgeEvent{Type: BridgeEventState, State: "connected"})
		}),
		nats.DisconnectErrHandler(func(nc *nats.Conn, err error) {
			emitBridgeEvent(BridgeEvent{Type: BridgeEventState, State: "disconnected"})
			c.logf("NATS disconnected: %v", err)
			if err == nil {
				return
			}
			if isAuthError(err) || protocol.IsProtocolUpgradeRequired(err.Error()) {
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
		if isAuthError(err) {
			c.handleAuthRejection(err.Error())
		}
		return fmt.Errorf("nats connect: %w", err)
	}
	c.logf("connected to NATS: %s", natsURL)

	// 精确订阅 tools.req（queue group 保证同 host 短暂多订阅也只投递一个成员）；
	// 开启 RTC 时再精确订阅 rtc.in 信令主题。均为非通配订阅，职责单一。
	toolsSubj, err := protocol.HostToolReqSubject(c.uid, c.hostID)
	if err != nil {
		nc.Close()
		return err
	}
	if _, err := nc.QueueSubscribe(toolsSubj, c.hostID, func(msg *nats.Msg) { go c.handleToolsMsg(msg) }); err != nil {
		nc.Close()
		return fmt.Errorf("subscribe tools.req: %w", err)
	}
	c.logf("listening on %s (queue %s)", toolsSubj, c.hostID)
	// rtc.in 对所有 Go host 订阅：不仅服务被叫（options.RTC），也收本端主动外呼 WebRTC 时的 answer/candidate。
	{
		rtcSubj, err := protocol.HostRTCInSubject(c.uid, c.hostID)
		if err != nil {
			nc.Close()
			return err
		}
		if _, err := nc.Subscribe(rtcSubj, func(msg *nats.Msg) { go c.handleRTCSignal(msg.Data) }); err != nil {
			nc.Close()
			return fmt.Errorf("subscribe rtc.in: %w", err)
		}
	}

	c.publishCaps(nc)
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
	if c.cmds != nil {
		c.cmds.close()
	}
	c.stopRTC()
	return nil
}

// ---- RTC 直连应答（2026-09-10，libs/rtc） ----

// startRTC 启动 RTC 应答服务：对称信令向对端 rtc.in 发布，票据由平台 Ed25519 私钥
// 签发、本端用平台公钥验签（不依赖静态 client_secret）。公钥未变时幂等复用；
// 平台重启换钥（如未配固定 issuer_seed 时随机密钥）后，重连自动换用新公钥重建服务。
func (c *Client) startRTC() error {
	c.rtcMu.Lock()
	epoch := c.rtcEpoch
	c.rtcMu.Unlock()

	pub, fetchErr := fetchRTCTicketPublicKey(resolveProtocolInfoURL(c.options().Host))
	if fetchErr != nil {
		c.rtcMu.RLock()
		hasSvc := c.rtcSvc != nil
		c.rtcMu.RUnlock()
		if hasSvc {
			c.logf("rtc ticket pubkey refresh failed, keep current service: %v", fetchErr)
			return nil
		}
		return fetchErr
	}
	c.rtcMu.Lock()
	if c.rtcEpoch != epoch {
		c.rtcMu.Unlock()
		return fmt.Errorf("rtc start superseded by concurrent stop")
	}
	if c.rtcSvc != nil && string(c.rtcPubKey) == string(pub) {
		c.rtcMu.Unlock()
		return nil
	}
	svc, err := rtc.New(c.newRTCConfig(pub))
	if err != nil {
		c.rtcMu.Unlock()
		return err
	}
	old := c.rtcSvc
	c.rtcSvc = svc
	c.rtcPubKey = append([]byte(nil), pub...)
	c.rtcMu.Unlock()
	if old != nil {
		old.Close()
		c.clearRemoteConns(old)
	}
	return nil
}

// refreshRTCOnReconnect 在 NATS 重连后异步刷新平台验签公钥（公钥未变时 startRTC 幂等复用）。
func (c *Client) refreshRTCOnReconnect() {
	if !c.options().RTC {
		return
	}
	if err := c.startRTC(); err != nil {
		c.logf("rtc pubkey refresh on reconnect failed: %v", err)
	}
}

// ensureRTC 返回当前可用的 rtcSvc：已有实例直接复用（外呼缓存未命中不再额外打 HTTP 拉公钥）；
// 公钥轮换刷新由 startRTC / refreshRTCOnReconnect 负责，本地尚无实例时在此首次启动。
func (c *Client) ensureRTC() (*rtc.Service, error) {
	c.rtcMu.RLock()
	svc := c.rtcSvc
	c.rtcMu.RUnlock()
	if svc != nil {
		return svc, nil
	}
	if err := c.startRTC(); err != nil {
		return nil, err
	}
	c.rtcMu.RLock()
	svc = c.rtcSvc
	c.rtcMu.RUnlock()
	if svc == nil {
		return nil, fmt.Errorf("RTC service unavailable")
	}
	return svc, nil
}

// newRTCConfig 装配 RTC 应答服务配置（抽出以便锁定关键接线）。
func (c *Client) newRTCConfig(pubKey ed25519.PublicKey) rtc.Config {
	return rtc.Config{
		HostID:          c.hostID,
		UserID:          c.uid,
		TicketPublicKey: pubKey,
		// 票据时效校验用平台校准时钟（宿主机系统时钟可能显著偏离平台）。
		Now:        clockNow,
		Dispatch:   c.HandleTool,
		Disconnect: c.DisconnectTools,
		Streams:    c.streamResolver,
		Send: func(sig *protocol.RtcSignal) {
			nc := c.connection()
			if nc == nil || sig.To == "" {
				return
			}
			subj, err := protocol.HostRTCInSubject(c.uid, sig.To)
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
		ClientVersion: c.options().Version,
		DeviceType:    c.options().DeviceType,
		Hostname:      hostname,
		DeviceInfo:    deviceInfo(),
		Mgmt:          c.buildMgmt(),
		ToolProtocols: []string{protocol.ToolProtocol},
		FS:            protocol.FSCaps{Actions: &actions},
		UIBridge:      c.getUIHandler() != nil,
	}
}

// buildMgmt advertises only the live generic transport, never a management code.
func (c *Client) buildMgmt() *protocol.MgmtCaps {
	c.rtcMu.RLock()
	defer c.rtcMu.RUnlock()
	if c.files == nil {
		return nil
	}
	m := &protocol.MgmtCaps{Transports: map[string]protocol.TransportCaps{"proxy": {Enabled: true, Protocol: protocol.ToolProtocol, Commands: []string{"fs"}}}}
	if c.rtcSvc != nil {
		commands := []string{"fs", "exec"}

		m.Transports["rtc"] = protocol.TransportCaps{Enabled: true, Protocol: protocol.RtcToolProtocol, Commands: commands}
	}
	return m
}
func (c *Client) stopRTC() {
	c.rtcMu.Lock()
	svc := c.rtcSvc
	c.rtcSvc = nil
	c.rtcPubKey = nil
	c.rtcEpoch++
	c.rtcMu.Unlock()
	if svc != nil {
		svc.Close()
		c.clearRemoteConns(svc)
	}
}

func (c *Client) publishCaps(nc *nats.Conn) {
	subj, err := protocol.CapsSubject(c.uid, c.hostID)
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
	c.resubscribeBridgeSubs(nc)
	go func() { defer close(done); c.heartbeatLoop(ctx, nc) }()
}

func (c *Client) closeConnection() {
	c.detachBridgeSubHandles()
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
		subj, err := protocol.PresenceSubject(c.uid, c.hostID)
		if err != nil {
			continue
		}
		data, _ := json.Marshal(c.buildPresence())
		nc.Publish(subj, data)
	}
}

// buildPresence 只在 Relay 表中存在真实附属通道时附带 attached 状态；绝不含父 Credential。
func (c *Client) buildPresence() map[string]any {
	presence := map[string]any{
		"host_id":        c.hostID,
		"credential_ver": c.credVer,
		"running":        1,
		"sent_at":        clockNow().UTC().Format(time.RFC3339),
	}
	if relay := c.options().NearbyRelay; relay != nil {
		if src, ok := relay.(NearbyPresenceProvider); ok {
			if attached := src.AttachedPresence(); len(attached) > 0 {
				presence["attached"] = attached
			}
		}
	}
	return presence
}

// authRejectLimit 是「连续拿着有效 token 仍被服务端拒绝」多少次后判定凭证真失效。
// 一次拒绝可能只是平台侧临时故障（auth callout 落库失败等），几次都拒绝才是吊销。
const authRejectLimit = 3

// authRejectWindow 是判死前必须跨越的最短时间：平台侧几十秒的临时鉴权故障
// 不应把一台健康设备打死（网络恢复后它本可自动重连）。
const authRejectWindow = 15 * time.Second

// authTracker 跟踪服务端鉴权拒绝的连续次数与时间窗。
//
// 平台侧几十秒的临时鉴权故障不应把一台健康设备打死（网络恢复后它本可自动重连）；
// 连续多次且跨过 authRejectWindow 才判死。
type authTracker struct {
	mu      sync.Mutex
	rejects int       // 连续被拒次数
	firstAt time.Time // 首次被拒的时刻（判死窗口起点）
}

// resetRejects 清零拒绝计数（连接成功后）。
func (t *authTracker) resetRejects() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rejects = 0
	t.firstAt = time.Time{}
}

// classify 判定一次鉴权拒绝：连续 strikes 次且跨越 authRejectWindow 后 fatal=true。
func (t *authTracker) classify(now time.Time) (strikes int, fatal bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rejects++
	if t.firstAt.IsZero() {
		t.firstAt = now
	}
	strikes = t.rejects
	return strikes, strikes >= authRejectLimit && now.Sub(t.firstAt) >= authRejectWindow
}

func (c *Client) markProtocolUpgradeRequired(detail, natsURL string) {
	message := "客户端协议版本过旧，请升级客户端（" + detail + "）"
	c.logf("FATAL: %s", message)
	writeState(State{Connected: false, HostID: c.hostID, NATSURL: natsURL, Version: c.options().Version, LastError: message})
	go func() {
		c.lifecycleMu.Lock()
		defer c.lifecycleMu.Unlock()
		c.protocolBlocked = true
		c.stopRTC()
		c.closeConnection()
	}()
}

// handleAuthRejection 处理服务端对 CONNECT 的鉴权拒绝。
// 连续多次且跨过时间窗才判死（平台侧几十秒的临时故障不该打死一台健康设备）。
func (c *Client) handleAuthRejection(reason string) {
	natsURL := ResolveNATSURL(c.options().Host)
	minVer, probeErr := fetchServerMinProtocol(c.options().Host)
	if probeErr == nil && !protocol.ProtocolVersionAtLeast(protocol.ConnectProtocolVersion, minVer) {
		c.markProtocolUpgradeRequired(fmt.Sprintf("服务端要求协议 >= %s，当前客户端协议为 %s", minVer, protocol.ConnectProtocolVersion), natsURL)
		return
	}
	if protocol.IsProtocolUpgradeRequired(reason) {
		c.markProtocolUpgradeRequired(reason, natsURL)
		return
	}
	strikes, fatal := c.auth.classify(time.Now())
	if !fatal {
		c.logf("NATS auth rejected: %s — retrying (%d/%d)", reason, strikes, authRejectLimit)
		writeState(State{Connected: false, HostID: c.hostID, NATSURL: natsURL, Version: c.options().Version,
			LastError: "凭证被平台拒绝，正在重试：" + reason, Retrying: true})
		return
	}
	message := "authentication failed — credential expired or revoked (re-ensure the device and restart)"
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
	if isAuthError(err) || (err != nil && protocol.IsProtocolUpgradeRequired(err.Error())) {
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
