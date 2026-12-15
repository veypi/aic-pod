package gui

import (
	pod "github.com/veypi/aic-pod/exec/pod"
)

// restartWorkspace 切换服务器后重建工作区：停执行层与旧的对账 goroutine，销毁主窗 /
// 保活窗 / 登录窗，按新服务器重新 open()。每个服务器是独立的 WebView2 profile，
// 登录 cookie 随 profile 落盘隔离，open() 用新服务器的 session 即自动带上其登录态。
// 各服务器的身份与授权由 cfg 分层保留（不清凭证、不 signOutAll）。
func restartWorkspace() {
	stopLink()
	pod.StopHost()
	closeKeepalive()
	closeLogin()
	if w := main.Swap(nil); w != nil && !w.IsDestroyed() {
		w.Destroy()
	}
	open()
}
