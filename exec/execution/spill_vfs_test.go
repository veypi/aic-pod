package execution

// spill_vfs_test.go 锁定 vfs 落盘目标（cloud）的惰性语义与 os 版一致：
// 小输出不触盘、溢出落盘、Close 后 Spill 补建、Size 与读回可用。

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/veypi/vfs"
)

func newTestVFS(t *testing.T) vfs.FS {
	t.Helper()
	fsys, err := vfs.Open(context.Background(), vfs.Config{
		Backend: vfs.BackendLocal,
		Local:   vfs.LocalConfig{Root: t.TempDir()},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fsys.Close() })
	return fsys
}

func TestSpillerFSSmallOutputNeverTouchesFS(t *testing.T) {
	t.Parallel()
	fsys := newTestVFS(t)
	p := "/u/u1/.sessions/s1/.exec/x.stdout.log"
	s := NewLogSpillerFS(fsys, p, 1024)
	if _, err := s.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	if s.Spilled() {
		t.Fatal("small output must not spill")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := fsys.Stat(p); err == nil {
		t.Fatal("file must not exist")
	}
	if n, err := s.Size(); err != nil || n != 6 {
		t.Fatalf("buffered size = %d, %v", n, err)
	}
}

func TestSpillerFSOverflowStreamsFullOutput(t *testing.T) {
	t.Parallel()
	fsys := newTestVFS(t)
	p := "/u/u1/.exec/x.log"
	s := NewLogSpillerFS(fsys, p, 16)
	payload := strings.Repeat("a", 100)
	if _, err := s.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	if !s.Spilled() {
		t.Fatal("overflow must spill")
	}
	if _, err := s.Write([]byte("tail")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := fsys.ReadFile(p)
	if err != nil || string(data) != payload+"tail" {
		t.Fatalf("log = %q, %v", data, err)
	}
	if n, err := s.Size(); err != nil || n != int64(len(payload)+4) {
		t.Fatalf("size = %d, %v", n, err)
	}
}

func TestSpillerFSPostCloseSpill(t *testing.T) {
	t.Parallel()
	fsys := newTestVFS(t)
	p := "/u/u1/.exec/y.log"
	s := NewLogSpillerFS(fsys, p, 1<<20)
	if _, err := s.Write([]byte("buffered full output\n")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Spill(); err != nil {
		t.Fatal(err)
	}
	data, err := fsys.ReadFile(p)
	if err != nil || string(data) != "buffered full output\n" {
		t.Fatalf("log = %q, %v", data, err)
	}
}

func TestLogPairFSPathsAndReadBack(t *testing.T) {
	t.Parallel()
	fsys := newTestVFS(t)
	out, errPath := "/u/u1/.exec/a.stdout.log", "/u/u1/.exec/a.stderr.log"
	pair := NewLogPairFS(fsys, out, errPath)
	if _, err := pair.Stdout.Write([]byte("out\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := pair.Stderr.Write([]byte("err\n")); err != nil {
		t.Fatal(err)
	}
	if err := pair.SpillAll(); err != nil {
		t.Fatal(err)
	}
	// vfs 暂存句柄 Close 才发布：执行结束收口后才可读回。
	if snap := pair.CloseResult(nil); snap.Err != nil {
		t.Fatal(snap.Err)
	}
	attrs := map[string]string{}
	pair.AttachPaths(attrs)
	if attrs["output"] != out || attrs["error_output"] != errPath {
		t.Fatalf("attrs = %+v", attrs)
	}
	// 全量恢复读回（Completed 的 full 路径依赖 pair.read）。
	rc, err := pair.read(out)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(rc)
	if closeErr := rc.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || string(data) != "out\n" {
		t.Fatalf("read back = %q, %v", data, err)
	}
}
