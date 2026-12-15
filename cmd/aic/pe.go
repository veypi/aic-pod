package main

import (
	"debug/pe"
	"io"
	"os"
)

// Windows 桌面版与命令行版是同一个 main 的两个链接产物，区别只在 PE 子系统：
//
//	桌面版（mygo build，-H=windowsgui）：双击启动，Windows 不给它控制台，
//	  stdout 无处可去、cmd 也不等它退出 → 只能进界面，不兼任命令行。
//	命令行版（go build，console 子系统）：单独下载，stdout 通、cmd 等它退出。
//
// 子系统是链接时写进 PE 可选头的，读它就知道自己是哪个产物——不要靠父进程猜
// （PowerToys Run / Flow Launcher 之类的启动器父进程不是 explorer.exe，会误判），
// 也不需要 console 版双击时再藏控制台窗口。
const imageSubsystemWindowsGUI = 2 // winnt.h IMAGE_SUBSYSTEM_WINDOWS_GUI

// launchedFromDesktop 报告本进程是不是 Windows 桌面版（GUI 子系统）。
// 读不到可执行文件、或它不是 PE（ELF / Mach-O / 脚本）时都是 false。
func launchedFromDesktop() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	f, err := os.Open(exe)
	if err != nil {
		return false
	}
	defer f.Close()
	return isGUISubsystem(f)
}

// isGUISubsystem 解析 PE 可选头的 Subsystem 字段（PE32 与 PE32+ 同字段名）。
func isGUISubsystem(r io.ReaderAt) bool {
	f, err := pe.NewFile(r)
	if err != nil {
		return false
	}
	switch oh := f.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		return oh.Subsystem == imageSubsystemWindowsGUI
	case *pe.OptionalHeader32:
		return oh.Subsystem == imageSubsystemWindowsGUI
	}
	return false
}
