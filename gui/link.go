package gui

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/creds"
	"github.com/veypi/aic-pod/exec/host"
	pod "github.com/veypi/aic-pod/exec/pod"
	"github.com/veypi/vigo/logv"
)

// Desktop GUI 会话模式：登录态直接使用 vb_access Cookie 换平台签发的 NATS ticket，
// 不再 Ensure/Issue 静态设备 Key。host_id 用 /api/link/ensure 复用该设备安装的常驻 host_id。
// UI 命令（tabs / ui 根命令）经 UICommandHandler 调工作区 WebView 上注册的 window.aicHost.ui.tabs / exec。

type guiSessionBridge struct {
	mu       sync.RWMutex
	platform string
	hostID   string
	uid      string
	access   string
}

var (
	linkDone   chan struct{}
	guiSession guiSessionBridge
)

func (g *guiSessionBridge) set(platform, hostID, uid, access string) {
	g.mu.Lock()
	g.platform, g.hostID, g.uid, g.access = platform, hostID, uid, access
	g.mu.Unlock()
}

func (g *guiSessionBridge) clear() {
	g.mu.Lock()
	g.platform, g.hostID, g.uid, g.access = "", "", "", ""
	g.mu.Unlock()
}

func (g *guiSessionBridge) auth() (platform, hostID, uid, access string) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.platform, g.hostID, g.uid, g.access
}

func (g *guiSessionBridge) sessionAuth() *host.SessionAuth {
	platform, hostID, uid, _ := g.auth()
	if hostID == "" || uid == "" || platform == "" {
		return nil
	}
	return &host.SessionAuth{
		HostID: hostID,
		UID:    uid,
		NatsToken: func(ctx context.Context) (string, error) {
			p, _, _, access := g.auth()
			if access == "" || p != cfg.Global.Host {
				return "", errors.New("session cookie access token unavailable")
			}
			// 统一 vbase JWT：NATS auth_token 直接使用原生 access JWT。
			return access, nil
		},
		Bearer: func(ctx context.Context) (string, error) {
			_, _, _, access := g.auth()
			if access == "" {
				return "", errors.New("session access token unavailable")
			}
			return access, nil
		},
	}
}

func startLink(web *mygo.Session, trigger <-chan struct{}) {
	stopLink()
	linkDone = make(chan struct{})
	go link(web, trigger, linkDone)
}

func stopLink() {
	if linkDone != nil {
		close(linkDone)
		linkDone = nil
	}
}

func link(web *mygo.Session, trigger <-chan struct{}, done <-chan struct{}) {
	// 5s 对账：及时把页面刷新后的新 vb_access 同步到 NATS 重连 ticket 与 HTTP Bearer 缓存。
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	host.SetRuntimeUICommandHandler(workspaceUICommandHandler)
	for {
		reconcileSession(web)
		select {
		case <-done:
			return
		case <-trigger:
		case <-t.C:
		}
	}
}

func reconcileSession(web *mygo.Session) {
	reconcileSessionWithCookies(func(name string) string { return cookie(web, name) })
}

// shouldEnterWorkspace 三方登录回跳收尾条件：登录窗仍开着且 refresh/access 有效。
func shouldEnterWorkspace(refresh, access string, loginOpen bool) bool {
	return loginOpen && refresh != "" && access != ""
}

// 在 link goroutine 上下文收尾进工作区（enterWorkspace 内部 closeLogin，幂等只执行一次），
// 不放回 OnDidNavigate 回调里做，避免 Windows WebView2 导航回调死锁。
func reconcileSessionWithCookies(cookieFn func(string) string) {
	platform := cfg.Global.Host
	refresh := cookieFn("vb_refresh")
	access := cookieFn("vb_access")
	lw := loginWin.Load()
	loginOpen := lw != nil && !lw.IsDestroyed()
	if refresh == "" {
		_, cachedHost, cachedUID, _ := guiSession.auth()
		if cachedHost != "" || cachedUID != "" {
			logv.Info().Msg("web session signed out — stopping session host")
			pod.StopHost()
			host.SetSessionAuthProvider(nil)
			guiSession.clear()
			if appHost != nil {
				appHost.setHostID("")
				appHost.pushHostIDToPage("")
			}
			clearLiveTabSession()
			clearTabSession(originOf(cfg.Global.HomeURL()))
		}
		return
	}
	if access == "" {
		// vb_access cookie 到期被浏览器自动清除而 vb_refresh 仍在时，页面刷新 cookie 前有空窗：
		// 保留运行中的 host 与已缓存会话，下一轮再同步新 access。
		return
	}

	uid, err := tokenUID(access)
	if err != nil || uid == "" {
		return
	}
	platformCached, hostCached, uidCached, _ := guiSession.auth()
	if hostCached == "" || uidCached != uid || platformCached != platform {
		// host_id 需要重新解析（换号/切服/首次登录）：停掉旧会话再 Ensure 新归属的常驻 host_id。
		pod.StopHost()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		hostID, ensuredUID, err := creds.EnsureHostOnly(ctx, platform, access, "desktop")
		cancel()
		if err != nil {
			logv.Warn().Msgf("session ensure host failed: %v", err)
			return
		}
		if ensuredUID != "" {
			uid = ensuredUID
		}
		guiSession.set(platform, hostID, uid, access)
		if appHost != nil {
			appHost.setHostID(hostID)
			appHost.pushHostIDToPage(hostID)
		}
		logv.Info().Msgf("web session host ready (host_id=%s)", hostID)
	} else {
		guiSession.set(platform, hostCached, uidCached, access)
		if appHost != nil && appHost.getHostID() != hostCached {
			appHost.setHostID(hostCached)
			appHost.pushHostIDToPage(hostCached)
		}
	}
	// 确保 provider 已装且宿主已启动（已运行时 StartHost 是幂等 no-op）。
	sess := guiSession.sessionAuth()
	if sess == nil {
		return
	}
	host.SetSessionAuthProvider(guiSession.sessionAuth)
	pod.StartHost()
	// 页面若刚加载完早于 host_id 就绪，补一次页面同步。
	if appHost != nil && appHost.window() != nil {
		appHost.pushHostIDToPage(sess.HostID)
	}
	if shouldEnterWorkspace(refresh, access, loginOpen) {
		enterWorkspace()
	}
}

// cookie 读会话里的平台 cookie（HttpOnly，页面读不到，Go 侧可读）。
func cookie(web *mygo.Session, name string) string {
	if cs, err := web.Cookies.List(mygo.CookieFilter{Name: name}); err == nil {
		for _, c := range cs {
			if c.Name == name {
				return c.Value
			}
		}
	}
	suffix := ""
	if len(name) > 3 && name[:3] == "vb_" {
		suffix = name[3:]
	}
	cs, err := web.Cookies.List(mygo.CookieFilter{})
	if err != nil || suffix == "" {
		return ""
	}
	for _, c := range cs {
		if c.HTTPOnly && len(c.Name) >= len(suffix) && c.Name[len(c.Name)-len(suffix):] == suffix {
			return c.Value
		}
	}
	return ""
}
