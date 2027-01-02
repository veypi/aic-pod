package gui

import (
	"context"
	"errors"
	"runtime"
	"time"

	"github.com/egoist/mygo/plugins/permissionflow"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 桌面系统权限行：macOS 检查辅助功能、屏幕录制、麦克风；其他桌面平台暂不显示该分组。
// 底层复用 MyGo permissionflow（purego 调系统框架，不依赖 cgo）。

type permItem struct {
	perm     permissionflow.Permission
	titleKey string
}

type permState struct {
	st  permissionflow.Status
	err error
}

type permSignals struct {
	state *ui.Signal[permState]
	busy  *ui.Signal[bool]
}

func desktopPermItems() []permItem {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return []permItem{
		{permissionflow.Accessibility, "settings.perm_accessibility"},
		{permissionflow.ScreenRecording, "settings.perm_screen"},
		{permissionflow.Microphone, "settings.perm_microphone"},
	}
}

func permStatusKey(err error, st permissionflow.Status) string {
	if err != nil {
		return "settings.perm_unknown"
	}
	if st == permissionflow.Granted {
		return "settings.perm_granted"
	}
	return "settings.perm_denied"
}

// permActionKey：麦克风未决定时走系统「申请」弹窗；已被拒后系统不再弹窗，改为直达设置页。
// 辅助功能与屏幕录制统一「去授权」（先触发系统申请写入 TCC 列表，再打开对应设置页）。
func permActionKey(perm permissionflow.Permission, st permissionflow.Status) string {
	if perm == permissionflow.Microphone {
		if st == permissionflow.NotDetermined {
			return "settings.perm_request"
		}
		return "settings.perm_open_settings"
	}
	return "settings.perm_authorize"
}

func requestPermission(perm permissionflow.Permission, st permissionflow.Status) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if perm == permissionflow.Microphone {
		if st == permissionflow.NotDetermined {
			_, err := permissionflow.Request(ctx, perm)
			return err
		}
		return permissionflow.OpenSettings(perm)
	}
	_, reqErr := permissionflow.Request(ctx, perm)
	openErr := permissionflow.OpenSettings(perm)
	if reqErr != nil {
		return reqErr
	}
	return openErr
}

func settingsPermissionRows(c *ui.Context, t func(string) string, failure *ui.Signal[string]) []func() {
	items := desktopPermItems()
	if len(items) == 0 {
		return nil
	}
	rows := make([]func(), 0, len(items)+1)
	ps := make([]*permSignals, len(items))
	for i, item := range items {
		st, err := permissionflow.Check(item.perm)
		ps[i] = &permSignals{
			state: ui.NewSignal(permState{st: st, err: err}),
			busy:  ui.NewSignal(false),
		}
	}

	refresh := func() {
		for i, item := range items {
			st, err := permissionflow.Check(item.perm)
			ps[i].state.Set(permState{st: st, err: err})
		}
	}
	// 窗口重新激活（从系统设置切回）时自动重查；首次建立 Watch 也会先跑一次 refresh。
	active := c.WindowActive()
	ui.Watch(func() bool { return active.Get() }, func(v, _ bool) {
		if v {
			refresh()
		}
	})

	permBtn := s.Of(settingsAction, s.Height(32), s.Padding(0, 12, 0, 12), s.Radius(8), s.FontSize(13), s.NoShrink(true))
	for i, item := range items {
		item, p := item, ps[i]
		rows = append(rows, func() {
			ui.Row().Style(settingsLine).Children(func() {
				ui.Text(t(item.titleKey)).Style(settingsLabel)
				ui.Spacer()
				ui.Text(func() string { return t(permStatusKey(p.state.Get().err, p.state.Get().st)) }).Style(
					s.Dynamic(func() s.Attr {
						color := s.Palette.TextMuted
						if p.state.Get().err == nil && p.state.Get().st == permissionflow.Granted {
							color = s.Palette.Success
						}
						return s.Of(s.FontSize(14), s.TextColor(color))
					}))
				ui.ButtonBase().Style(permBtn).Disabled(func() bool { return p.busy.Get() }).OnClick(func() {
					if p.busy.Get() {
						return
					}
					p.busy.Set(true)
					st := p.state.Get().st
					go func() {
						reqErr := requestPermission(item.perm, st)
						c.Post(func() {
							p.busy.Set(false)
							next, err := permissionflow.Check(item.perm)
							p.state.Set(permState{st: next, err: err})
							if reqErr != nil && !errors.Is(reqErr, context.DeadlineExceeded) {
								failure.Set(t("settings.operation_failed") + "：" + reqErr.Error())
							}
						})
					}()
				}).Children(func() {
					ui.Text(func() string { return t(permActionKey(item.perm, p.state.Get().st)) })
				})
			})
		})
	}
	rows = append(rows, func() {
		ui.Column().Style(settingsBody).Children(func() {
			ui.Text(t("settings.perm_hint_mac")).Style(settingsHint)
		})
	})
	return rows
}
