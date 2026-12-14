package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBundleIdentifier(t *testing.T) {
	dir := t.TempDir()
	contents := filepath.Join(dir, "ivec ai.app", "Contents")
	if err := os.MkdirAll(filepath.Join(contents, "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
	<key>CFBundleName</key><string>ivec ai</string>
	<key>CFBundleIdentifier</key><string>ai.ivec.desktop</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(contents, "MacOS", "aic")
	if got := bundleIdentifier(exe); got != "ai.ivec.desktop" {
		t.Fatalf("bundleIdentifier = %q", got)
	}
	// 不在 .app 里（CLI 软链、go build 产物）→ 空
	if got := bundleIdentifier("/usr/local/bin/aic"); got != "" {
		t.Fatalf("bundleIdentifier(cli) = %q, want empty", got)
	}
	if got := plistString([]byte(plist), "CFBundleMissing"); got != "" {
		t.Fatalf("missing key = %q", got)
	}
}

// TestLaunchedAsAppNeedsOwnBundleID：终端里继承的 __CFBundleIdentifier（终端自己的 id）
// 不能被当成「从 Finder 启动」；测试二进制不在 .app 里，永远不是。
func TestLaunchedAsAppNeedsOwnBundleID(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	t.Setenv("__CFBundleIdentifier", "com.github.wez.wezterm")
	if launchedAsApp() {
		t.Fatal("terminal-inherited bundle id must not count as an app launch")
	}
	t.Setenv("__CFBundleIdentifier", "ai.ivec.desktop")
	if launchedAsApp() {
		t.Fatal("test binary is not inside an .app")
	}
}
