package indexer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/veypi/aic-pod/exec/walkrules"
	"github.com/veypi/vsh/commands"
)

func TestCandidatesFilesAndScope(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "a.go"), "Alpha beta\n")
	writeIndexFile(t, filepath.Join(root, "sub", "b.txt"), "gamma\n")
	writeIndexFile(t, filepath.Join(root, "short.txt"), "x\n")

	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return len(paths) == 3
	})

	paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical + "/sub"})
	if !ok || len(paths) != 1 || paths[0] != canonical+"/sub/b.txt" {
		t.Fatalf("subroot files = %v, %v", paths, ok)
	}
	if _, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonicalRootPath(t, t.TempDir())}); ok {
		t.Fatal("outside index roots must fall back to live search")
	}
}

func TestWatcherCreateModifyRenameAndDelete(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "a.txt")
	writeIndexFile(t, name, "before\n")
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return len(paths) == 1
	})

	writeIndexFile(t, name, "after\n")
	created := filepath.Join(root, "new", "created.txt")
	writeIndexFile(t, created, "created\n")
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/new/created.txt")
	})

	renamed := filepath.Join(root, "new", "renamed.txt")
	if err := os.Rename(created, renamed); err != nil {
		t.Fatal(err)
	}
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/new/renamed.txt") && !slices.Contains(paths, canonical+"/new/created.txt")
	})
	if err := os.Remove(renamed); err != nil {
		t.Fatal(err)
	}
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return !slices.Contains(paths, canonical+"/new/renamed.txt")
	})
}

func TestSymlinkedRootKeepsCallerPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires additional Windows privileges")
	}
	actual := t.TempDir()
	writeIndexFile(t, filepath.Join(actual, "a.txt"), "content\n")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(actual, link); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Roots: []string{link}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, link)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/a.txt")
	})
}

func TestHiddenCandidatesRequireOptIn(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "visible.txt"), "visible\n")
	writeIndexFile(t, filepath.Join(root, ".git", "config"), "hidden\n")
	if err := os.WriteFile(filepath.Join(root, ".git", "object"), []byte{0xff, 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return len(paths) == 1 && paths[0] == canonical+"/visible.txt"
	})
	// 索引不收录隐藏目录，--hidden 查询必须退回实时走查（ok=false）。
	if paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{
		Root: canonical, IncludeHidden: true,
	}); ok {
		t.Fatalf("IncludeHidden query must fall back to live search, got %v", paths)
	}
}

// 三条跳过规则在索引侧的口径（与 fsx 走查一致）：
//  1. 隐藏目录（.xxx）不进索引
//  2. 自定义忽略目录（node_modules/vendor/…）不进索引
//  3. 规模限制（子节点数/深度）不进索引
//
// 默认清单不含 dist/build/target/coverage：那些名字常是用户自己的业务目录。
func TestSkipsNoiseTreesAndFallsBackForExplicitNoiseRoot(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "visible.txt"), "visible\n")
	writeIndexFile(t, filepath.Join(root, "node_modules", "ignored.txt"), "ignored\n")
	writeIndexFile(t, filepath.Join(root, "dist", "kept.txt"), "kept\n")
	writeIndexFile(t, filepath.Join(root, ".hidden", "skipped.txt"), "hidden\n")
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return len(paths) == 2
	})
	paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical})
	if !ok {
		t.Fatal("file query must be served by the index")
	}
	if slices.Contains(paths, canonical+"/node_modules/ignored.txt") {
		t.Fatalf("noise tree entered candidates: %v", paths)
	}
	if !slices.Contains(paths, canonical+"/dist/kept.txt") {
		t.Fatalf("dist must stay searchable: %v", paths)
	}
	if slices.Contains(paths, canonical+"/.hidden/skipped.txt") {
		t.Fatalf("hidden dir entered candidates: %v", paths)
	}
	if _, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical + "/node_modules"}); ok {
		t.Fatal("explicit noise root must use the live walker")
	}
}

// 条目级错误不能让整次 build 失败，否则 watcher 事件会持续触发重建。
func TestBuildSkipsUnreadableEntries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses permission bits")
	}
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "visible.txt"), "visible\n")
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	writeIndexFile(t, filepath.Join(locked, "hidden.txt"), "hidden\n")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)

	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return len(paths) == 1 && paths[0] == canonical+"/visible.txt"
	})
}

// 文件数超限后只留下了部分文件名，必须让整个根退回实时走查。
func TestFileBudgetOverflowFallsBack(t *testing.T) {
	root := &indexRoot{
		path: "/work", files: map[string]struct{}{"/work/a.txt": {}},
		ready: true, overflow: true,
	}
	s := &Service{roots: []*indexRoot{root}}
	if paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: "/work"}); ok {
		t.Fatalf("overflowed index must not serve partial files: %v", paths)
	}
	if root.apply(map[string]struct{}{"/work/a.txt": {}}) {
		t.Fatal("overflowed index must request a full rebuild on the next change")
	}
}

// canonicalRootPath returns the index's canonical form of a native path.
func canonicalRootPath(t *testing.T, native string) string {
	t.Helper()
	canonical, _, err := canonicalRoot(native)
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}

func waitCandidates(t *testing.T, s *Service, query commands.FileIndexQuery, predicate func([]string) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		paths, ok := s.Candidates(context.Background(), query)
		if ok && predicate(paths) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	paths, ok := s.Candidates(context.Background(), query)
	t.Fatalf("index condition not reached; last = %v, %v", paths, ok)
}

func writeIndexFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 索引不按深度裁剪：深度上限相对搜索根，由查询侧判定。
func TestIndexKeepsDeepTreesBecauseDepthIsRelativeToSearchRoot(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k")
	writeIndexFile(t, filepath.Join(deep, "leaf.txt"), "leaf\n")
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/a/b/c/d/e/f/g/h/i/j/k/leaf.txt")
	})
}

// 增量路径必须与全量构建共用 walkrules，并对规模跳过留痕。
func TestIncrementalAddTreeFollowsWalkRules(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "visible.txt"), "visible\n")
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/visible.txt")
	})

	buildDir := filepath.Join(root, "build")
	writeIndexFile(t, filepath.Join(buildDir, "kept.txt"), "kept\n")
	rr := s.roots[0]
	rr.mu.Lock()
	added := rr.addTree(buildDir)
	rr.mu.Unlock()
	if !added {
		t.Fatal("incremental addTree failed")
	}
	names, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical})
	if !ok {
		t.Fatal("file listing must be served by the index")
	}
	if !slices.Contains(names, canonical+"/build/kept.txt") {
		t.Fatalf("build/ must be indexed on incremental add: %v", names)
	}

	big := filepath.Join(root, "big")
	for i := 0; i < walkrules.DefaultMaxChildren+1; i++ {
		writeIndexFile(t, filepath.Join(big, fmt.Sprintf("f%d.txt", i)), "content\n")
	}
	rr.mu.Lock()
	added = rr.addTree(big)
	rr.mu.Unlock()
	if !added {
		t.Fatal("incremental addTree failed")
	}
	names, _ = s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical})
	underBig := 0
	for _, n := range names {
		if strings.Contains(n, "/big/") {
			underBig++
		}
	}
	if underBig > 0 {
		t.Fatalf("oversized dir must be skipped by the incremental path: %d files under /big/", underBig)
	}
	skipped := s.SkippedDirs(canonical)
	if !slices.ContainsFunc(skipped, func(sk walkrules.Skip) bool {
		return sk.Reason == walkrules.ReasonBreadth
	}) {
		t.Fatalf("breadth skip must be recorded: %+v", skipped)
	}
}

// watcher 对新建文件常直接报文件路径，单文件事件也必须逐级守目录规则。
func TestIncrementalSingleFileEventFollowsWalkRules(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "visible.txt"), "visible\n")
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/visible.txt")
	})

	rr := s.roots[0]
	fire := func(name string) {
		t.Helper()
		writeIndexFile(t, name, "content\n")
		if !rr.apply(map[string]struct{}{name: {}}) {
			t.Fatal("incremental apply failed")
		}
	}

	fire(filepath.Join(root, "src", "main.txt"))
	fire(filepath.Join(root, "node_modules", "nm.txt"))
	fire(filepath.Join(root, ".secret", "h.txt"))

	names, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical})
	if !ok {
		t.Fatal("file listing must be served by the index")
	}
	if !slices.Contains(names, canonical+"/src/main.txt") {
		t.Fatalf("normal file event must be indexed: %v", names)
	}
	for _, banned := range []string{"/node_modules/", "/.secret/"} {
		for _, n := range names {
			if strings.Contains(n, banned) {
				t.Fatalf("%s must not be indexed via single-file events: %v", banned, names)
			}
		}
	}
	skipped := s.SkippedDirs(canonical)
	for _, reason := range []walkrules.Reason{walkrules.ReasonIgnoreDir, walkrules.ReasonHidden} {
		if !slices.ContainsFunc(skipped, func(sk walkrules.Skip) bool { return sk.Reason == reason }) {
			t.Fatalf("skip reason %s must be recorded: %+v", reason, skipped)
		}
	}
}
