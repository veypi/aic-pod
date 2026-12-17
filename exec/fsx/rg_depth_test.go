package fsx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/veypi/vfs"
)

// TestLiveSearchDepthIsRelativeToSearchRoot 锁定实时走查的深度上限相对搜索根计算。
func TestLiveSearchDepthIsRelativeToSearchRoot(t *testing.T) {
	root := t.TempDir()
	// vfs Local 不接受 symlink 路径（macOS 的 /var → /private/var）：用解析后的路径。
	if resolved, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = resolved
	}
	// 第 10 层目录里的文件：相对搜索根目录层数 10 → 在限内。
	allowed := filepath.Join(root, "a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "ok.txt")
	// 第 11 层目录里的文件：目录层数 11 > 10 → 排除。
	deep := filepath.Join(root, "a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "deep.txt")
	for _, p := range []string{allowed, deep} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	back, err := vfs.Open(context.Background(), vfs.Config{Backend: vfs.BackendLocal, Local: vfs.LocalConfig{Root: "/"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { back.Close() })
	env := &Env{FS: back, Workdir: root}
	res := runFS(t, env, map[string]any{"action": "rg", "path": root, "pattern": "needle"})
	out := res.Content
	if !strings.Contains(out, "ok.txt") {
		t.Fatalf("file at depth 10 must be searchable: %s", out)
	}
	if strings.Contains(out, "deep.txt") {
		t.Fatalf("file below the depth limit must be excluded: %s", out)
	}
	if !strings.Contains(out, "depth:1") {
		t.Fatalf("depth limit must leave a trace in the note: %s", out)
	}
}
