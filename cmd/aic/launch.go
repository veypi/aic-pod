package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/veypi/aic-pod/gui"
)

// launchedAsApp：从桌面外壳启动——没有参数、没有终端，直接进界面。
// macOS 是 Finder / Dock / open -a 的 .app；Windows 是桌面版 exe（GUI 子系统，见 pe.go）。
//
// macOS 给这类进程注入 __CFBundleIdentifier = 应用自己的 bundle id；终端里继承的是
// 终端的 id（com.github.wez.wezterm 之类），脚本 / 服务管理器则没有。必须比对
// 「自己的 bundle id」，否则终端里任何自动化调 bare `aic` 都会弹界面。
func launchedAsApp() bool {
	if !gui.Available() {
		return false
	}
	switch runtime.GOOS {
	case "darwin":
		exe, err := os.Executable()
		if err != nil {
			return false
		}
		id := bundleIdentifier(exe)
		return id != "" && os.Getenv("__CFBundleIdentifier") == id
	case "windows":
		// 桌面版与命令行版是两个产物：GUI 子系统的没有控制台、只能进界面，
		// console 子系统的是单独下载的命令行。判据读自己的 PE 头，不猜父进程。
		return launchedFromDesktop()
	}
	return false
}

// bundleIdentifier 读可执行文件所在 .app 的 Info.plist（<app>.app/Contents/MacOS/<exe>）；
// 不在 .app 里（CLI 软链、go build 产物）返回空。
func bundleIdentifier(exe string) string {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "..", "Info.plist"))
	if err != nil {
		return ""
	}
	return plistString(b, "CFBundleIdentifier")
}

// plistString 从 XML plist 里取一个 <string> 值（Info.plist 结构固定，不需要完整解析器）。
func plistString(b []byte, key string) string {
	tag := "<key>" + key + "</key>"
	s := string(b)
	i := strings.Index(s, tag)
	if i < 0 {
		return ""
	}
	rest := s[i+len(tag):]
	j, k := strings.Index(rest, "<string>"), strings.Index(rest, "</string>")
	if j < 0 || k < j {
		return ""
	}
	return rest[j+len("<string>") : k]
}
