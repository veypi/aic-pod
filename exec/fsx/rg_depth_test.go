package fsx

import (
	"context"
	"path"
	"strings"
	"testing"

	"github.com/veypi/vfs"
)

// TestLiveSearchDepthIsRelativeToSearchRoot 锁定实时走查的深度上限相对搜索根计算。
// 走 vfs 虚拟路径建树（Local 根 = 临时目录）：Windows 上虚拟路径与 OS 路径形态
// 不同（主机侧由 hostfs View 映射），不能再假设 OS 路径可直接当 FS 路径用。
func TestLiveSearchDepthIsRelativeToSearchRoot(t *testing.T) {
	back, err := vfs.Open(context.Background(), vfs.Config{
		Backend: vfs.BackendLocal,
		Local:   vfs.LocalConfig{Root: t.TempDir()},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { back.Close() })

	// 第 10 层目录里的文件：相对搜索根目录层数 10 → 在限内。
	allowed := "/a/b/c/d/e/f/g/h/i/j/ok.txt"
	// 第 11 层目录里的文件：目录层数 11 > 10 → 排除。
	deep := "/a/b/c/d/e/f/g/h/i/j/k/deep.txt"
	for _, p := range []string{allowed, deep} {
		if err := back.MkdirAll(path.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := back.WriteFile(p, []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := &Env{FS: back, Workdir: "/"}
	res := runFS(t, env, map[string]any{"action": "rg", "path": "/", "pattern": "needle"})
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
