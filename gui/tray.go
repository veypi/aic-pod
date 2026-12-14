package gui

import (
	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/mobile/brand"
	"github.com/veypi/vigo/logv"
)

// installTray 建托盘（打开 / 设置 / 退出）。窗口关闭只是隐藏，进程（= 执行层）继续跑；
// 真正退出走托盘、Cmd+Q 或 aic stop。
func installTray() {
	_, err := mygo.NewTray(mygo.TrayOptions{
		Icon:           brand.TrayIcon,
		IconIsTemplate: true,
		ToolTip:        "ivec ai",
		Menu: mygo.NewMenu([]*mygo.MenuItem{
			{Label: "打开", Click: func(*mygo.MenuItem, *mygo.Window) { show() }},
			{Label: "设置…", Click: func(*mygo.MenuItem, *mygo.Window) { openSettings() }},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}),
	})
	if err != nil {
		logv.Warn().Msgf("tray: %v", err)
	}
}
