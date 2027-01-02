package gui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
)

const (
	wmSysCommand  = 0x0112
	scKeyMenuMask = 0xFFF0
	scKeyMenu     = 0xF100
)

// nativeKeyEvent：Windows 菜单加速键回调 → 页面桥（bridge.js）的标准 KeyboardEvent。
var nativeKeyEvent = mygo.NewEvent[nativeKeyPayload]("desktop.nativekey")

type nativeKeyPayload struct {
	Type  string `json:"type"`
	Key   string `json:"key"`
	Code  string `json:"code"`
	Alt   bool   `json:"altKey"`
	Ctrl  bool   `json:"ctrlKey"`
	Shift bool   `json:"shiftKey"`
	Meta  bool   `json:"metaKey"`
}

// desktopKeymap 对齐前端 os/keymap.js 的 { leader: ['alt'], bindings: { space: 'launcher' } }。
type desktopKeymap struct {
	Leader   []string          `json:"leader"`
	Bindings map[string]string `json:"bindings"`
}

func defaultDesktopKeymap() desktopKeymap {
	return desktopKeymap{
		Leader:   []string{"alt"},
		Bindings: map[string]string{"space": "launcher", "f": "max_window", "r": "reload_page", "w": "close_window"},
	}
}

type desktopAccelSpec struct {
	Acc     string // MyGo accelerator.Parse 格式，如 "Alt+Space"
	Label   string
	Payload nativeKeyPayload
}

// scKeyMenuCommand 报告 WM_SYSCOMMAND 的 SC_KEYMENU（Alt / F10 菜单键激活）。
// 无边框窗口挂上加速键菜单表后 w.hmenu != 0，MyGo 会对 SC_KEYMENU 弹隐藏菜单栏浮层；
// 这类菜单激活在 OS 快捷键窗口一律吞掉（不影响 SC_CLOSE 的 Alt+F4 与鼠标窗口菜单）。
func scKeyMenuCommand(msg uint32, wParam uintptr) bool {
	return msg == wmSysCommand && wParam&scKeyMenuMask == scKeyMenu
}

// desktopAccelSpecs 把 keymap 配置转成确定顺序的原生加速键定义。
func desktopAccelSpecs(km desktopKeymap) []desktopAccelSpec {
	var alt, ctrl, shift, meta bool
	var modAcc []string
	for _, raw := range km.Leader {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "alt":
			alt = true
		case "ctrl", "control":
			ctrl = true
		case "shift":
			shift = true
		case "meta", "super":
			meta = true
		}
	}
	// 固定修饰键顺序，去重且结果稳定。
	if ctrl {
		modAcc = append(modAcc, "Ctrl")
	}
	if alt {
		modAcc = append(modAcc, "Alt")
	}
	if shift {
		modAcc = append(modAcc, "Shift")
	}
	if meta {
		modAcc = append(modAcc, "Super")
	}
	if len(modAcc) == 0 || len(km.Bindings) == 0 {
		return nil
	}

	keys := make([]string, 0, len(km.Bindings))
	for k := range km.Bindings {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]desktopAccelSpec, 0, len(keys))
	for _, k := range keys {
		k = strings.ToLower(strings.TrimSpace(k))
		accKey, code, domKey, ok := keymapBindingKey(k)
		if !ok {
			continue
		}
		acc := strings.Join(append(append([]string(nil), modAcc...), accKey), "+")
		out = append(out, desktopAccelSpec{
			Acc:   acc,
			Label: k,
			Payload: nativeKeyPayload{
				Type: "keydown", Key: domKey, Code: code,
				Alt: alt, Ctrl: ctrl, Shift: shift, Meta: meta,
			},
		})
	}
	return out
}

// keymapBindingKey 把 keymap.js normalizeCode 的键名映射回加速器键名与 DOM code/key。
func keymapBindingKey(k string) (accKey, code, domKey string, ok bool) {
	switch k {
	case "space":
		return "Space", "Space", " ", true
	case "enter":
		return "Enter", "Enter", "Enter", true
	case "escape":
		return "Escape", "Escape", "Escape", true
	case "tab":
		return "Tab", "Tab", "Tab", true
	case "backspace":
		return "Backspace", "Backspace", "Backspace", true
	case "delete":
		return "Delete", "Delete", "Delete", true
	case "insert":
		return "Insert", "Insert", "Insert", true
	case "home":
		return "Home", "Home", "Home", true
	case "end":
		return "End", "End", "End", true
	case "pageup":
		return "PageUp", "PageUp", "PageUp", true
	case "pagedown":
		return "PageDown", "PageDown", "PageDown", true
	case "arrowup", "up":
		return "Up", "ArrowUp", "ArrowUp", true
	case "arrowdown", "down":
		return "Down", "ArrowDown", "ArrowDown", true
	case "arrowleft", "left":
		return "Left", "ArrowLeft", "ArrowLeft", true
	case "arrowright", "right":
		return "Right", "ArrowRight", "ArrowRight", true
	}
	if len(k) == 1 {
		c := k[0]
		switch {
		case c >= 'a' && c <= 'z':
			return strings.ToUpper(k), "Key" + strings.ToUpper(k), k, true
		case c >= '0' && c <= '9':
			return k, "Digit" + k, k, true
		}
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(k, "f")); err == nil && strings.HasPrefix(k, "f") && n >= 1 && n <= 24 && strconv.Itoa(n) == strings.TrimPrefix(k, "f") {
		name := fmt.Sprintf("F%d", n)
		return name, name, name, true
	}
	return "", "", "", false
}
