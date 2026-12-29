// Package gui 是桌面界面：与执行层同进程（MyGo 窗口）。
//
// aic start 在「交互式终端 + 有桌面会话」时进入这里：pod.Start() 起执行层，
// MyGo 起平台页窗口与 SharedWorker 保活窗；退出（关窗 / Cmd+Q / Ctrl+C / SIGTERM）
// 时 pod.Stop()。无界面形态（aic start -foreground、托管服务、无头环境）不经过本包。
package gui

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans" // MyGo 自己的控件文案（对话框按钮、菜单）随应用语言出中文
	"github.com/veypi/aic-pod/core/cfg"
	pod "github.com/veypi/aic-pod/exec/pod"
)

// quitting：退出流程已开始（关窗不再拦成隐藏）。被取消的退出在 OnQuitCanceled 复位。
var quitting atomic.Bool

// appHost 是本次运行绑定的桥服务（Run 里建好，窗口打开时接上会话与窗口）。
var appHost *Host

// appAuth 是本次运行的原生认证（OPAQUE 登录 / 刷新 / 登出）。
var appAuth *authClient

// Available 报告当前环境是否可能开窗口。只做廉价排除（ssh / 容器 / 服务会话），
// 真正的失败由 App.Run 报错，例如 macOS 上没有 Aqua 会话。
func Available() bool {
	switch runtime.GOOS {
	case "linux":
		return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
	case "darwin":
		return os.Getenv("SSH_TTY") == "" && os.Getenv("SSH_CONNECTION") == ""
	case "windows":
		return os.Getenv("SESSIONNAME") != "Services"
	}
	return false
}

// Forward 把命令行转给已运行的界面实例（它收到后唤起窗口），返回 true 表示已转交。
// 没有实例可转交时返回 false——调用方不得据此再起一个：单实例锁在拿不到
// 用户专属目录时会退化为「不加锁照常运行」，此时 false 不代表对方已退出。
func Forward() bool {
	if isolate() != nil {
		return false
	}
	return !mygo.App.RequestSingleInstanceLock()
}

// Run 起界面与执行层并阻塞到退出。已有界面实例时把命令行转给它（它唤起窗口），
// 本进程立即返回。
func Run() error {
	if err := isolate(); err != nil {
		return err
	}
	if !mygo.App.RequestSingleInstanceLock() {
		return nil
	}
	installCLI()
	registerOpaque()
	pages, err := newPageStorage()
	if err != nil {
		return err
	}
	appHost = newHost(pages, loadPreferences())
	appAuth = &authClient{web: appHost.session, opaque: &opaqueBridge{}}
	applyTheme(appHost.preference("theme"))
	applyLocale(appHost.preference("locale"))
	mygo.BindAs("Host", appHost)
	mygo.BindAs("Desktop", &Desktop{host: appHost})
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { quitting.Store(true) })
	mygo.App.OnQuitCanceled(func() { quitting.Store(false) })
	cfg.DeviceType = "desktop"
	if err := pod.Start(); err != nil {
		return err
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			appHost.nearby.close()
			pages.close()
			pod.Stop()
		})
	}
	mygo.App.OnQuit(stop)
	mygo.App.OnSecondInstance(func([]string, string) { show() })
	mygo.App.WhenReady(open)
	err = mygo.App.Run()
	stop()
	if err != nil {
		return fmt.Errorf("界面启动失败（当前会话可能没有图形环境）：%w", err)
	}
	return nil
}

// appName 是本实例的界面身份（isolate 设定）：单实例锁与 web 会话数据都按它区分。
var appName = "aic"

// applyTheme 让原生窗口跟随设备偏好（auto 跟随系统）。
func applyTheme(theme string) {
	switch theme {
	case themeLight:
		mygo.Theme.SetSource(mygo.ThemeLight)
	case themeDark:
		mygo.Theme.SetSource(mygo.ThemeDark)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
}

// applyLocale 让 MyGo 的应用语言跟随设备偏好。必须声明应用写过的语言：MyGo 把
// 「应用语言」放在第一位设给 WebView2 环境（Windows 上即 navigator.language），
// 不声明就认作只写了英文，页面语言会和系统反着。英文在前——用户语言两者都不匹配时
// 回落到英文。显式选择经 MYGO_LOCALE 传入：只管本次运行，不另存一份状态。
func applyLocale(pref string) {
	mygo.App.SetLanguages("en", "zh-Hans")
	switch pref {
	case localeZhCN, localeEnUS:
		os.Setenv("MYGO_LOCALE", pref)
	default:
		os.Unsetenv("MYGO_LOCALE")
	}
}

// isolate 让界面实例的身份跟随状态根：单实例锁按应用名区分，web 会话用同名具名
// session（默认 session 是全机共享的 WKWebsiteDataStore，多实例会串登录态），
// 界面自身的数据（窗口状态等）放在 <状态根>/gui。必须在取锁之前调用。
func isolate() error {
	dir, err := cfg.StateDir()
	if err != nil {
		return err
	}
	if os.Getenv(cfg.StateDirEnv) != "" {
		sum := sha256.Sum256([]byte(dir))
		appName += "-" + hex.EncodeToString(sum[:4])
	}
	mygo.App.SetName(appName)
	mygo.App.SetVersion(strings.TrimPrefix(cfg.Version, "v"))
	mygo.App.SetPath(mygo.PathUserData, filepath.Join(dir, "gui"))
	return nil
}
