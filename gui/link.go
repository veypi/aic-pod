package gui

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/creds"
	"github.com/veypi/aic-pod/core/protocol"
	"github.com/veypi/aic-pod/exec/host"
	pod "github.com/veypi/aic-pod/exec/pod"
	"github.com/veypi/vigo/logv"
)

// rederiveCooldown：凭证被判失效后重新派生的最小间隔——服务端持续拒绝时不能每分钟
// 轮换一次凭证（每次派生都换代）。
const rederiveCooldown = 5 * time.Minute

// linkDone 是当前对账 goroutine 的停止信号：切换服务器时先停掉旧的，再按新会话
// 起一个新的——旧会话继续 reconcile 会拿旧服务器的 cookie 去新服务器派生凭证。
var linkDone chan struct{}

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

// link 维护「web 会话 ↔ 设备凭证 ↔ 执行层」三者一致。页面每次导航（登录 / 登出 /
// 换账号完成）立刻对账一次，否则每分钟一次。
func link(web *mygo.Session, trigger <-chan struct{}, done <-chan struct{}) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	var (
		seen       bool      // 本次运行里见过登录会话
		lastDerive time.Time // 上次派生尝试（失效重派生的冷却基准）
	)
	for {
		select {
		case <-done:
			return
		default:
		}
		seen, lastDerive = reconcile(web, seen, lastDerive)
		select {
		case <-done:
			return
		case <-trigger:
		case <-t.C:
		}
	}
}

// reconcile 对账一次，返回（是否见过会话，上次派生时间）。
func reconcile(web *mygo.Session, seen bool, lastDerive time.Time) (bool, time.Time) {
	if cookie(web, "vb_refresh") == "" {
		if !seen {
			// 启动时就没登录：设备凭证独立于 web 会话，不动它（无界面绑定、只开界面
			// 还没登录的用户不该被清凭证）。
			return false, lastDerive
		}
		// 会话在本次运行中消失 = 登出：没有会话就没有设备身份。
		logv.Info().Msg("web session signed out — stopping the device and clearing its credential")
		clearLiveTabSession()
		clearTabSession(originOf(cfg.Global.HomeURL()))
		pod.StopHost()
		if err := creds.Clear(); err != nil {
			logv.Warn().Msgf("clear credential: %v", err)
		}
		return false, lastDerive
	}
	token := cookie(web, "vb_access")
	if token == "" {
		return true, lastDerive // access token 过期，页面会自己刷新；下一轮再来
	}
	// 已登录且登录窗还开着（三方授权回跳 / 密码登录后）：进工作区收尾。
	// 放在 reconcile（link goroutine）而不是 webview 导航回调里——导航回调中做
	// signedIn + enterWorkspace 会在 Windows WebView2 上死锁（登录转圈、设置白屏）。
	if loginWin.Load() != nil {
		enterWorkspace()
	}
	cur := creds.Current()
	forceIssue := false
	uid, _ := tokenUID(token)
	if !seen {
		logv.Info().Msgf("web session signed in (uid=%s)", uid)
	}
	switch {
	case cur == "":
	case uid != "" && credentialUID(cur) != uid:
		logv.Info().Msg("web session switched account — re-deriving the device credential")
		pod.StopHost()
	case credentialInvalid():
		if time.Since(lastDerive) < rederiveCooldown {
			return true, lastDerive // 冷却中：不拿失效凭证反复去撞
		}
		logv.Warn().Msg("device credential rejected by the platform — re-issuing")
		pod.StopHost()
		forceIssue = true
	default:
		pod.StartHost() // 凭证就绪：执行层没起（启动时还没凭证 / 退避已放弃）就补起
		return true, lastDerive
	}
	var res *creds.Result
	var err error
	if forceIssue {
		res, err = creds.Refresh(context.Background(), cfg.Global.Host, token)
	} else {
		res, err = creds.Ensure(context.Background(), cfg.Global.Host, token)
	}
	if err != nil {
		logv.Warn().Msgf("ensure/issue device credential: %v", err)
		return true, time.Now()
	}
	logv.Info().Msgf("device credential ready (host_id=%s, reused=%t)", res.HostID, res.Reused)
	pod.StartHost()
	return true, time.Now()
}

// cookie 读会话里的平台 cookie（HttpOnly，页面读不到，Go 侧可读）。
// 名字前缀可配（JWT.CookiePrefix，默认 vb_），按后缀兜底。
func cookie(web *mygo.Session, name string) string {
	if cs, err := web.Cookies.List(mygo.CookieFilter{Name: name}); err == nil {
		for _, c := range cs {
			if c.Name == name {
				return c.Value
			}
		}
	}
	suffix := strings.TrimPrefix(name, "vb_")
	cs, err := web.Cookies.List(mygo.CookieFilter{})
	if err != nil {
		return ""
	}
	for _, c := range cs {
		if c.HTTPOnly && strings.HasSuffix(c.Name, suffix) {
			return c.Value
		}
	}
	return ""
}

// credentialUID 取设备凭证所属账号；凭证形态非法时为空（按「不是这个账号」处理）。
func credentialUID(key string) string {
	c, err := protocol.ParseDeviceCredential(key)
	if err != nil {
		return ""
	}
	return c.UID
}

// credentialInvalid：平台判死了本机凭证——启动期格式/代次不符，或运行期连续鉴权拒绝。
func credentialInvalid() bool {
	st, ok := host.ReadState()
	if !ok {
		return false
	}
	// 持续 Authorization Violation 也算：pod 初次连接把它当暂时性（NATS 槽位未释放）
	// 退避重试，但运行期持续鉴权拒绝就是凭证问题（与平台不匹配/被吊销）——必须
	// 重新派生，否则旧凭证一直失效、只能用户手动删配置才能自愈（2026-12-16 踩中）。
	// Derive 对仍有效的凭证会重用（reused=true，无害），对失效/不匹配的才派新凭证。
	return strings.Contains(st.LastError, "invalid credential key") ||
		strings.Contains(st.LastError, "credential expired or revoked") ||
		strings.Contains(st.LastError, "Authorization Violation")
}
