//go:build windows

package gui

import (
	"sync"
	"syscall"

	"github.com/egoist/mygo"
	"github.com/veypi/vigo/logv"
)

const (
	gwlpWndProc = ^uintptr(3) // -4
	wmNCDestroy = 0x0082
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procGetWindowLongPtr = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtr = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProc   = user32.NewProc("CallWindowProcW")
	procDefWindowProc    = user32.NewProc("DefWindowProcW")

	// sysMenuSubs 记录 hwnd → 原窗口过程；窗口销毁（WM_NCDESTROY）时还原并删除。
	sysMenuSubsMu sync.Mutex
	sysMenuSubs   = map[uintptr]uintptr{}
)

// installDesktopKeyFilter 安装 Windows 快捷键接管：
//  1. 先用默认 keymap 建隐藏菜单加速键表——无边框窗口 barless() 为真，不会画出菜单栏，
//     但 MyGo 的 AcceleratorKeyPressed 会用 w.accels 在 WebView2 加速器层直接截住组合键；
//  2. 子类化主窗口吞掉所有 SC_KEYMENU，避免 w.hmenu != 0 时未绑定 Alt 键弹出隐藏菜单栏。
func installDesktopKeyFilter(win *mygo.Window) {
	if win == nil {
		return
	}
	hwnd := win.NativeHandle()
	if hwnd == 0 {
		return
	}
	applyDesktopKeymap(win, defaultDesktopKeymap())
	sysMenuSubsMu.Lock()
	defer sysMenuSubsMu.Unlock()
	if _, ok := sysMenuSubs[hwnd]; ok {
		return
	}
	oldProc, _, _ := procGetWindowLongPtr.Call(hwnd, gwlpWndProc)
	if oldProc == 0 {
		logv.Warn().Msgf("SC_KEYMENU filter: GetWindowLongPtrW failed (hwnd=%x)", hwnd)
		return
	}
	sysMenuSubs[hwnd] = oldProc
	prev, _, callErr := procSetWindowLongPtr.Call(hwnd, gwlpWndProc, sysMenuWndProcCallback())
	if prev == 0 {
		delete(sysMenuSubs, hwnd)
		logv.Warn().Msgf("SC_KEYMENU filter: SetWindowLongPtrW failed (hwnd=%x): %v", hwnd, callErr)
	}
}

// applyDesktopKeymap 用页面当前 keymap 重建加速键菜单项；不画菜单栏，仅借其 AcceleratorKeyPressed 钩子。
func applyDesktopKeymap(win *mygo.Window, km desktopKeymap) {
	if win == nil {
		return
	}
	specs := desktopAccelSpecs(km)
	if len(specs) == 0 {
		win.SetMenu(mygo.NewMenu(nil))
		return
	}
	items := make([]*mygo.MenuItem, 0, len(specs))
	for _, spec := range specs {
		spec := spec
		items = append(items, &mygo.MenuItem{
			Label:       spec.Label,
			Accelerator: spec.Acc,
			Click: func(_ *mygo.MenuItem, w *mygo.Window) {
				if w == nil {
					w = win
				}
				// 不调用阻塞式 Page.Eval（AcceleratorKeyPressed 输入同步期间禁止跨进程 COM 往返）。
				_ = nativeKeyEvent.Emit(w, spec.Payload)
			},
		})
	}
	// 菜单项不能 Hidden（buildMenu 会跳过 Hidden 项，不注册加速键）；菜单栏本身因 barless 不显示。
	win.SetMenu(mygo.NewMenu([]*mygo.MenuItem{{Label: "·", Submenu: items}}))
	logv.Info().Msgf("Desktop native accelerators synced: %d bindings", len(items))
}

var (
	sysMenuCbOnce sync.Once
	sysMenuCb     uintptr
)

func sysMenuWndProcCallback() uintptr {
	sysMenuCbOnce.Do(func() {
		sysMenuCb = syscall.NewCallback(sysMenuWindowProc)
	})
	return sysMenuCb
}

func sysMenuWindowProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	sysMenuSubsMu.Lock()
	oldProc := sysMenuSubs[hwnd]
	sysMenuSubsMu.Unlock()

	if oldProc == 0 {
		r, _, _ := procDefWindowProc.Call(hwnd, uintptr(msg), wParam, lParam)
		return r
	}
	if msg == wmNCDestroy {
		sysMenuSubsMu.Lock()
		if sysMenuSubs[hwnd] != 0 {
			procSetWindowLongPtr.Call(hwnd, gwlpWndProc, oldProc)
			delete(sysMenuSubs, hwnd)
		}
		sysMenuSubsMu.Unlock()
	}
	if scKeyMenuCommand(msg, wParam) {
		return 0
	}
	r, _, _ := procCallWindowProc.Call(oldProc, hwnd, uintptr(msg), wParam, lParam)
	return r
}
