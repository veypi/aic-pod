//go:build windows

package main

import (
	"os"
	"strings"
	"testing"
)

// TestProcessInfoSelf：自己的进程一定在快照里，且能拿到可执行名。
func TestProcessInfoSelf(t *testing.T) {
	name, alive := processInfo(os.Getpid())
	if !alive {
		t.Fatal("own process must be alive")
	}
	if !strings.HasSuffix(strings.ToLower(name), ".exe") {
		t.Fatalf("unexpected process name %q", name)
	}
	if comm, ok := processComm(os.Getpid()); !ok || comm != name {
		t.Fatalf("processComm = %q, %v; want %q, true", comm, ok, name)
	}
	if !processAlive(os.Getpid()) {
		t.Fatal("processAlive must agree with processInfo")
	}
}

// TestProcessInfoInvalidPID：非法 pid 一律按「不存活」处理，不 panic。
func TestProcessInfoInvalidPID(t *testing.T) {
	for _, pid := range []int{0, -1} {
		if _, alive := processInfo(pid); alive {
			t.Fatalf("pid %d must not be alive", pid)
		}
	}
}
