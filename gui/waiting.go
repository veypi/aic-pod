package gui

import (
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/veypi/vigo/logv"
)

// retryPlatformURL 只重试同 origin 的 http(s) 失败地址，不跨站、不跳回固定首页。
func retryPlatformURL(rawURL, origin string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	base, err := url.Parse(origin)
	if err != nil {
		return "", false
	}
	if !strings.EqualFold(u.Scheme, base.Scheme) || !strings.EqualFold(u.Host, base.Host) {
		return "", false
	}
	return u.String(), true
}

// watchPlatform 平台页加载失败时保留当前 WebView（不跳自定义等待页、不拆页面会话），
// 按原失败地址退避重试。期间用户已导航到别的地址或加载已成功时，旧定时器重试作废。
func watchPlatform(win *mygo.Window, home string) {
	page := win.Page()
	origin := originOf(home)
	var mu sync.Mutex
	var attempt int32
	var generation uint64

	page.OnDidNavigate(func(rawURL string) {
		if strings.HasPrefix(rawURL, origin+"/") || rawURL == origin {
			mu.Lock()
			attempt = 0
			generation++
			mu.Unlock()
		}
	})
	page.OnDidFailLoad(func(err *mygo.LoadError) {
		if err.Code == -999 { // -999：导航被新导航打断（正常）
			return
		}
		target, ok := retryPlatformURL(err.URL, origin)
		if !ok {
			return
		}
		mu.Lock()
		attempt++
		generation++
		gen := generation
		n := attempt
		mu.Unlock()

		logv.Warn().Msgf("platform page failed to load (%s): %v", target, err)
		time.AfterFunc(retryDelay(n), func() {
			mu.Lock()
			stale := generation != gen
			mu.Unlock()
			if stale || quitting.Load() {
				return
			}
			if err := page.LoadURL(target); err != nil {
				logv.Warn().Msgf("retry platform page: %v", err)
			}
		})
	})
}

// retryDelay 第 n 次失败后的重试间隔：2s、4s、8s、16s，之后封顶 16s。
func retryDelay(attempt int32) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 4 {
		attempt = 4
	}
	return time.Duration(1<<attempt) * time.Second
}
