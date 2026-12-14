package gui

import (
	"html"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/client-bridge"
	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/vigo/logv"
)

// shellScheme 是应用自有的界面页（目前只有等待页）：平台不可达时也总能打开。
const shellScheme = "aic-shell"

// registerShell 注册等待页的 scheme；必须在建窗口之前调用。
func registerShell() {
	mygo.Protocol.Handle(shellScheme, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(waitingHTML(cfg.Global.Host, loginLang())))
	}))
}

// watchPlatform 盯主窗口的平台页：主框架加载失败（平台没起 / 网络断了）就换等待页，
// 退避后自动重试；重新连上后清零退避。旧壳 did-fail-load → loading.html + 退避重试的等价物。
func watchPlatform(win *mygo.Window, home string) {
	page := win.Page()
	origin := originOf(home)
	var attempt atomic.Int32
	page.OnDidNavigate(func(url string) {
		if strings.HasPrefix(url, origin) {
			attempt.Store(0)
		}
	})
	page.OnDidFailLoad(func(err *mygo.LoadError) {
		// -999 是导航被新导航打断（正常）；不是平台地址的失败不管。
		if err.Code == -999 || !strings.HasPrefix(err.URL, origin) {
			return
		}
		logv.Warn().Msgf("platform page failed to load: %v", err)
		if err := page.LoadURL(shellScheme + "://localhost/waiting.html"); err != nil {
			logv.Warn().Msgf("show waiting page: %v", err)
		}
		n := attempt.Add(1)
		time.AfterFunc(retryDelay(n), func() {
			if err := page.LoadURL(home); err != nil {
				logv.Warn().Msgf("retry platform page: %v", err)
			}
		})
	})
}

// retryDelay 是第 n 次失败后的重试间隔：2s、4s、8s、16s，之后封顶 16s。
func retryDelay(attempt int32) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 4 {
		attempt = 4
	}
	return time.Duration(1<<attempt) * time.Second
}

// waitingHTML 是等待页：一句状态加平台地址，样式跟随系统的浅 / 深色。
func waitingHTML(host, lang string) string {
	t := func(key string) string { return clientbridge.T(lang, key) }
	return `<!DOCTYPE html>
<html lang="` + html.EscapeString(lang) + `">
<head><meta charset="utf-8"><title>ivec ai</title>
<style>
html,body{height:100%;margin:0}
body{display:flex;align-items:center;justify-content:center;background:#f1f8ff;color:#111827;
  font:15px/1.6 -apple-system,BlinkMacSystemFont,"PingFang SC","Helvetica Neue",sans-serif}
@media (prefers-color-scheme:dark){body{background:#000;color:#f1f8ff}}
.box{text-align:center;max-width:420px;padding:24px}
.dot{width:28px;height:28px;margin:0 auto 18px;border-radius:50%;border:3px solid rgba(127,127,127,.25);
  border-top-color:currentColor;animation:spin 1s linear infinite}
@keyframes spin{to{transform:rotate(360deg)}}
h1{font-size:17px;font-weight:600;margin:0 0 6px}
p{margin:0;opacity:.6;font-size:13px;word-break:break-all}
</style></head>
<body><div class="box"><div class="dot"></div>
<h1>` + html.EscapeString(t("loading.connecting")) + `</h1>
<p>` + html.EscapeString(host) + `</p>
<p>` + html.EscapeString(t("loading.retry")) + `</p>
</div></body></html>`
}
