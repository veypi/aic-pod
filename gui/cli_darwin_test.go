//go:build darwin

package gui

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeApp 造一个 .app 结构，返回其中可执行文件的路径。
func fakeApp(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "ivec ai.app", "Contents", "MacOS", "ivec ai")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 实现会对 exe 做 EvalSymlinks（macOS 上 /var 是 /private/var 的软链），
	// 断言一律用解析后的路径。
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestInstallCLISymlinkCreatesAndIsIdempotent(t *testing.T) {
	exe := fakeApp(t)
	link := filepath.Join(t.TempDir(), "bin", "aic")

	changed, err := installCLISymlink(exe, link)
	if err != nil || !changed {
		t.Fatalf("first install: changed=%v err=%v", changed, err)
	}
	target, err := os.Readlink(link)
	if err != nil || target != exe {
		t.Fatalf("link target = %q, %v; want %q", target, err, exe)
	}

	changed, err = installCLISymlink(exe, link)
	if err != nil || changed {
		t.Fatalf("second install must be a no-op: changed=%v err=%v", changed, err)
	}
}

func TestInstallCLISymlinkUpdatesStaleLink(t *testing.T) {
	exe := fakeApp(t)
	link := filepath.Join(t.TempDir(), "bin", "aic")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/old/location/ivec ai", link); err != nil {
		t.Fatal(err)
	}
	changed, err := installCLISymlink(exe, link)
	if err != nil || !changed {
		t.Fatalf("stale link should be replaced: changed=%v err=%v", changed, err)
	}
	target, _ := os.Readlink(link)
	if target != exe {
		t.Fatalf("link target = %q, want %q", target, exe)
	}
}

func TestInstallCLISymlinkKeepsUserFile(t *testing.T) {
	exe := fakeApp(t)
	link := filepath.Join(t.TempDir(), "bin", "aic")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(link, []byte("user's own aic"), 0o755); err != nil {
		t.Fatal(err)
	}
	changed, err := installCLISymlink(exe, link)
	if err == nil || changed {
		t.Fatalf("user file must not be replaced: changed=%v err=%v", changed, err)
	}
	b, _ := os.ReadFile(link)
	if string(b) != "user's own aic" {
		t.Fatalf("user file was modified: %q", b)
	}
}

func TestInstallCLISymlinkSkipsNonAppBinary(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "aic")
	if err := os.WriteFile(exe, []byte("dev build"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "bin", "aic")
	changed, err := installCLISymlink(exe, link)
	if err != nil || changed {
		t.Fatalf("non-app binary must not be linked: changed=%v err=%v", changed, err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("link should not exist, lstat err=%v", err)
	}
}
