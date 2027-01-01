package gui

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/exec/host"
	pod "github.com/veypi/aic-pod/exec/pod"
)

// Desktop 是平台页的桌面管理面（window.aicDesktop）：窗口控制 + 本机执行层的状态 / 日志 / 设置。
// 执行层与界面同进程，start / stop 就是同进程执行层的连接与断开。
type Desktop struct{ host *Host }

// Window 窗口控制（平台页桌面工具栏的按钮）。
func (d *Desktop) Window(action string) (any, error) {
	win := d.host.window()
	if win == nil {
		return nil, errors.New("窗口未就绪")
	}
	switch action {
	case "minimise":
		win.Minimize()
	case "maximise":
		if win.IsMaximized() {
			win.Unmaximize()
		} else {
			win.Maximize()
		}
	case "close":
		win.Hide() // 关窗 = 隐藏（托盘常驻，执行层继续跑）
	case "fullscreen":
		win.SetFullScreen(!win.IsFullScreen())
	case "restore":
		win.Restore()
		win.Show()
		win.Focus()
	default:
		return nil, fmt.Errorf("unsupported window action: %s", action)
	}
	return d.state(), nil
}

// Screenshot 截取平台页可见位图（base64 data URL），供平台 page 截图指令在桌面端走
// 原生 capturePage，避免浏览器 getDisplayMedia 要求的用户手势。
func (d *Desktop) Screenshot() (any, error) {
	win := d.host.window()
	if win == nil {
		return nil, errors.New("窗口未就绪")
	}
	png, err := win.CapturePage()
	if err != nil {
		return nil, err
	}
	if len(png) == 0 {
		return nil, errors.New("空截图")
	}
	return map[string]any{"data_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}, nil
}

// Local 本机管理面（平台页 hosts 页的「本机」面板）。
func (d *Desktop) Local(name string, args json.RawMessage) (any, error) {
	switch name {
	case "get_config":
		view := cfg.SettingsSnapshot()
		view.Key = "" // 设备凭证不向网页暴露
		return view, nil
	case "set_config":
		var upd cfg.SettingsUpdate
		if err := decode(args, &upd); err != nil {
			return nil, err
		}
		if err := applySettings(upd); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "get_status":
		return d.state(), nil
	case "get_log":
		return map[string]any{"log": logTail()}, nil
	case "start":
		pod.StartHost()
		return d.state(), nil
	case "stop":
		pod.StopHost()
		return d.state(), nil
	}
	return nil, fmt.Errorf("unsupported local method: %s", name)
}

// Shortcuts 同步平台页 OS 快捷键表到原生窗口加速键（Windows 走 WebView2 AcceleratorKeyPressed）。
func (d *Desktop) Shortcuts(action string, args json.RawMessage) (any, error) {
	switch action {
	case "set":
		var km desktopKeymap
		if err := decode(args, &km); err != nil {
			return nil, err
		}
		w := d.host.window()
		if w == nil {
			return nil, errors.New("窗口未就绪")
		}
		applyDesktopKeymap(w, km)
		return map[string]any{"ok": true}, nil
	}
	return nil, fmt.Errorf("unsupported shortcuts method: %s", action)
}

func (d *Desktop) state() map[string]any {
	st, _ := host.ReadState()
	name, _ := os.Hostname()
	return map[string]any{
		"running":  host.Running(),
		"host_id":  st.HostID,
		"hostname": name,
		"version":  cfg.Version,
	}
}

// logTail 取日志文件末尾（最多 64 KiB）。
func logTail() string {
	path, err := cfg.LogPath()
	if err != nil {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	const max = 64 << 10
	off := info.Size() - max
	if off < 0 {
		off = 0
	}
	b := make([]byte, info.Size()-off)
	if _, err := f.ReadAt(b, off); err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	return strings.TrimLeft(string(b), "\n")
}
