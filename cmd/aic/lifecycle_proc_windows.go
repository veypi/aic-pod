//go:build windows

package main

import (
	"encoding/csv"
	"os"
	"strconv"
	"strings"
)

// processComm 取进程可执行名；进程不存在或不可读 → ok=false。
var processComm = func(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	out, err := runCommand("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/FO", "CSV", "/NH")
	if err != nil {
		return "", false
	}
	rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil || len(rows) == 0 || len(rows[0]) == 0 {
		return "", false
	}
	name := strings.TrimSpace(rows[0][0])
	// 无匹配时 tasklist 输出提示行而不是 CSV 行
	if name == "" || !strings.HasSuffix(strings.ToLower(name), ".exe") {
		return "", false
	}
	return name, true
}

// processAlive Windows 以 tasklist 能取到进程名为准。
var processAlive = func(pid int) bool {
	_, ok := processComm(pid)
	return ok
}

// stopProcess 终止执行层进程（Windows 无 SIGTERM；桌面窗口请用应用内退出）。
var stopProcess = func(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
