//go:build !aic_desktop

package main

import (
	"errors"
	"os"
)

// 无 aic_desktop tag 的 CLI 构建不含桌面界面（见 desktop_ui.go）。
func guiAvailable() bool { return false }

var (
	guiRun     = func() error { return errors.New("此 CLI 构建不含桌面界面，请安装桌面版（ivec ai）") }
	guiForward = func() bool { return false }
)

func showAlert(message, detail string) {
	if detail != "" {
		message += "\n" + detail
	}
	_, _ = os.Stderr.WriteString(message + "\n")
}
