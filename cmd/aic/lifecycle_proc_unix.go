//go:build !windows

package main

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// 三个进程原语都是变量：测试可注入；沙箱里 ps 可能被拒，调用方按 ok=false 处理。

// processAlive 用 signal 0 探测存活（EPERM 也视为存活）。
var processAlive = func(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// processComm 取进程可执行名（仅用于旧版 state.json 无 exe 字段的回退核验）。
var processComm = func(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	out, err := runCommand("ps", "-p", strconv.Itoa(pid), "-o", "comm=")
	if err != nil {
		return "", false
	}
	name := strings.TrimSpace(out)
	return name, name != ""
}

// stopProcess 对执行层进程发 SIGTERM（pod 收到后优雅退出并写回未连接状态）。
var stopProcess = func(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Signal(syscall.SIGTERM)
}
