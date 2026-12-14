package gui

import (
	"github.com/egoist/mygo"
)

// Alert 用原生对话框报一个启动错误：Finder / Dock 启动的 .app 没有终端可看，
// 静默退出等于「点了没反应」。点完按钮即退出。
func Alert(message, detail string) {
	mygo.App.OnWindowAllClosed(func() {}) // 没有窗口也不自动退出
	mygo.App.WhenReady(func() {
		go func() {
			_, _ = mygo.Dialog.Message(mygo.MessageOptions{
				Type:    mygo.MessageError,
				Title:   "ivec ai",
				Message: message,
				Detail:  detail,
				Buttons: []string{"好"},
			})
			mygo.App.Quit()
		}()
	})
	_ = mygo.App.Run()
}
