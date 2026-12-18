//go:build aic_desktop

package main

import "github.com/veypi/aic-pod/gui"

// 桌面版（make mygo-*：GOFLAGS=-tags=aic_desktop）才内嵌 MyGo 界面。
// CLI 构建（无 tag）走 desktop_cli.go 的空实现：CLI 是纯 Go 单二进制，
// 直接引 gui 会带进 mygo → purego/fakecgo，Linux 下被迫动态链接 glibc。

func guiAvailable() bool { return gui.Available() }

var (
	guiRun     = gui.Run
	guiForward = gui.Forward
)

func showAlert(message, detail string) { gui.Alert(message, detail) }
