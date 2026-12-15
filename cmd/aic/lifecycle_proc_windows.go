//go:build windows

package main

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processInfo 用 Toolhelp32 进程快照取进程身份（可执行名 + 是否存活）。
//
// 旧实现是跑 tasklist /FI "PID eq n"：tasklist 是 console 程序，而桌面版是 GUI
// 子系统、自身没有控制台，Windows 于是给 tasklist 新开一个控制台窗口——双击启动时
// 那一闪而过的黑框就是它（runningInstance 只要 state.json 里有旧 pid 就会调
// processAlive → 每次双击都闪）。走原生 API 后不再拉任何子进程，也不依赖
// tasklist 在受限环境里可用。
func processInfo(pid int) (name string, alive bool) {
	if pid <= 0 {
		return "", false
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return "", false
	}
	for {
		if int(pe.ProcessID) == pid {
			// ExeFile 只是文件名（ivec ai.exe），与 tasklist CSV 第一列同形。
			return windows.UTF16ToString(pe.ExeFile[:]), true
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			return "", false
		}
	}
}

// processComm 取进程可执行名；进程不存在或不可读 → ok=false。
var processComm = func(pid int) (string, bool) {
	return processInfo(pid)
}

// processAlive Windows 以进程快照里有没有这个 pid 为准。
var processAlive = func(pid int) bool {
	_, alive := processInfo(pid)
	return alive
}

// stopProcess 终止执行层进程（Windows 无 SIGTERM；桌面窗口请用应用内退出）。
var stopProcess = func(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
