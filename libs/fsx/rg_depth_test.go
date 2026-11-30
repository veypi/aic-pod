package fsx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/veypi/vigo/contrib/ufs"
	"github.com/veypi/vsh/commands"
)

// fakeFileIndex 是最小 FileIndex 实现（接口只有 Candidates 一个方法）。
type fakeFileIndex struct{ files []string }

func (f *fakeFileIndex) Candidates(ctx context.Context, q commands.FileIndexQuery) ([]string, bool) {
	return f.files, true
}

// TestIndexedSearchDepthIsRelativeToSearchRoot 锁定：索引路径下的深度上限相对
// **搜索根**算——用户在 ~/aic 里搜，深度就从 ~/aic 起算（索引是按索引根预建的，
// 按索引根判会把深层目录整棵丢掉，走查却能搜到 ⇒ 两侧结果不一致，
// 2026-11-30 实测）。
func TestIndexedSearchDepthIsRelativeToSearchRoot(t *testing.T) {
	root := t.TempDir()
	// ufs 不接受 symlink 路径（macOS 的 /var → /private/var）：用解析后的路径。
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
	back, err := ufs.NewLocalFS("/")
	if err != nil {
		t.Fatal(err)
	}
	env := &Env{
		FS:        back,
		Workdir:   root,
		FileIndex: &fakeFileIndex{files: []string{allowed, deep}},
	}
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
