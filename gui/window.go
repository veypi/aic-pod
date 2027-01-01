package gui

import (
	"net/url"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/mobile/brand"
	"github.com/veypi/vigo/logv"
)

var (
	main      atomic.Pointer[mygo.Window]
	keepalive atomic.Bool
)

// open 建主窗口（平台页）与桥。没登录时它先藏着，由原生登录窗接手；
// 登录后 enterWorkspace 加载平台页并显示。
func open() {
	home := cfg.Global.HomeURL()
	// 每个服务器一个独立、持久化的 WebView2 profile（具名 session）：登录 cookie
	// 随 profile 落盘、按服务器隔离，切换时随 session 自动加载，无需手动存档/恢复。
	// 两窗共用同一 session：同源同存储，SharedWorker 才能共享。
	web := mygo.NewSession(appName + "-" + cfg.ServerKey(cfg.Global.Host))
	appHost.attach(web, nil)
	signedIn := appAuth.signedIn()
	start := "about:blank"
	var tabBoot *tabSessionBoot
	if signedIn {
		start, tabBoot = workspaceStart(home)
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:     "ivec ai",
		URL:       start,
		Frameless: true, // 平台页自绘工具栏与窗口按钮（.desktop + aicDesktop），不用原生标题栏
		Hidden:    !signedIn,
		Width:     1280,
		Height:    820,
		MinWidth:  640,
		MinHeight: 480,
		StateKey:  "main",
		Page: mygo.PageOptions{
			Session:              web,
			TrustedOrigins:       []string{originOf(home)}, // 平台页可调 Host / Desktop 桥
			PreloadScript:        desktopScript(preferences{Theme: appHost.preference("theme"), Locale: appHost.preference("locale")}, tabBoot),
			BackgroundThrottling: mygo.ThrottlingOff,
		},
	})
	main.Store(win)
	// Windows 下 WebView2 原生加速器层吃掉 Alt 组合键：挂隐藏菜单加速键表截住后推回页面 keymap。
	installDesktopKeyFilter(win)
	appHost.attach(web, win)
	watchPlatform(win, home)
	// 渲染进程崩了（WebKit 崩 / 内存压力）就重载，别停在白屏。
	win.Page().OnRenderProcessGone(func(reason string) {
		logv.Warn().Msgf("platform page render process gone (%s) — reloading", reason)
		win.Page().Reload()
	})
	go func() {
		// 记一行：原生「跟随系统」与 webview 的 navigator.language 应当同源，便于排查两边语言不一致。
		if lang, err := mygo.EvalAs[string](win.Page(), "navigator.language"); err == nil {
			logv.Info().Msgf("界面语言：用户首选 %v，应用 %s，webview navigator.language=%s", mygo.App.PreferredLanguages(), mygo.App.Locale(), lang)
		}
	}()
	// 图标：终端里跑的裸二进制没有 .app 可读，macOS 会给 Dock 一个通用图标；这里运行期补上。
	if err := mygo.App.Dock.SetIcon(brand.AppIcon); err != nil {
		logv.Debug().Msgf("dock icon: %v", err)
	}
	if err := win.SetIcon(brand.AppIcon); err != nil {
		logv.Debug().Msgf("window icon: %v", err)
	}
	// 关窗 = 隐藏（托盘常驻，执行层继续跑）；真正退出时放行。
	win.OnClose(func(e *mygo.CloseEvent) {
		if quitting.Load() {
			return
		}
		e.PreventDefault()
		win.Hide()
	})
	// 页面每次导航（登录 / 登出 / 换账号完成）立刻试一次把登录态接到执行层，否则每分钟复查。
	trigger := make(chan struct{}, 1)
	win.Page().OnDidNavigate(func(string) {
		select {
		case trigger <- struct{}{}:
		default:
		}
	})
	startLink(web, trigger)
	trayOnce.Do(installTray)
	if signedIn {
		ensureKeepalive()
	} else {
		openLogin()
	}
}

// show 把界面唤到前台（托盘 / 第二个实例）：已登录进工作区，否则回登录窗。
func show() {
	if appAuth.signedIn() {
		if w := main.Load(); w != nil {
			w.Restore()
			w.Show()
			w.Focus()
		}
		return
	}
	openLogin()
}

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return raw
	}
	return u.Scheme + "://" + u.Host
}
