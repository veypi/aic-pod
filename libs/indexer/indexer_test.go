package indexer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/veypi/aic-pod/libs/walkrules"
	"github.com/veypi/vsh/commands"
)

func TestCandidatesContentFilesAndScope(t *testing.T) {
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
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) == 3
	})

	paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"alpha"}})
	if !ok || len(paths) != 1 || paths[0] != canonical+"/a.go" {
		t.Fatalf("content candidates = %v, %v", paths, ok)
	}
	paths, ok = s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical + "/sub", FilesOnly: true})
	if !ok || len(paths) != 1 || paths[0] != canonical+"/sub/b.txt" {
		t.Fatalf("subroot files = %v, %v", paths, ok)
	}
	if _, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"x"}}); ok {
		t.Fatal("short literal must fall back to live search")
	}
	if _, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonicalRootPath(t, t.TempDir()), FilesOnly: true}); ok {
		t.Fatal("outside index_roots must fall back to live search")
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
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) == 1
	})

	writeIndexFile(t, name, "needle content\n")
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/a.txt")
	})
	created := filepath.Join(root, "new", "created.txt")
	writeIndexFile(t, created, "needle in created\n")
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/new/created.txt")
	})

	renamed := filepath.Join(root, "new", "renamed.txt")
	if err := os.Rename(created, renamed); err != nil {
		t.Fatal(err)
	}
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/new/renamed.txt") && !slices.Contains(paths, canonical+"/new/created.txt")
	})
	if err := os.Remove(renamed); err != nil {
		t.Fatal(err)
	}
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return !slices.Contains(paths, canonical+"/new/renamed.txt")
	})
}

func TestSymlinkedRootKeepsCallerPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires additional Windows privileges")
	}
	actual := t.TempDir()
	writeIndexFile(t, filepath.Join(actual, "a.txt"), "needle\n")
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
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/a.txt")
	})
}

func TestHiddenCandidatesRequireOptIn(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "visible.txt"), "needle\n")
	writeIndexFile(t, filepath.Join(root, ".git", "config"), "needle\n")
	if err := os.WriteFile(filepath.Join(root, ".git", "object"), []byte{0xff, 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}}, func(paths []string) bool {
		return len(paths) == 1 && paths[0] == canonical+"/visible.txt"
	})
	// 索引不收录隐藏目录，--hidden 查询必须退回实时走查（ok=false）：
	// 若用索引做候选，.git/config 这类文件会被整个漏掉——给错结果比慢更糟。
	if paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{
		Root: canonical, Literals: []string{"needle"}, IncludeHidden: true,
	}); ok {
		t.Fatalf("IncludeHidden query must fall back to live search, got %v", paths)
	}
}

// 三条跳过规则在索引侧的口径（与 fsx 走查一致）：
//  1. 隐藏目录（.xxx）不进索引
//  2. 自定义忽略目录（node_modules/vendor/…）不进索引
//  3. 规模限制（子节点数/深度）不进索引
//
// 规则 2 的默认清单**不含** dist/build/target/coverage：那些名字常是用户
// 自己的业务目录（"刚好命名一致又有用"），按名字一刀切会误伤——本测试用
// dist/ 锁住这一点：它必须被索引收录。
func TestSkipsNoiseTreesAndFallsBackForExplicitNoiseRoot(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "visible.txt"), "needle\n")
	writeIndexFile(t, filepath.Join(root, "node_modules", "ignored.txt"), "needle\n")
	writeIndexFile(t, filepath.Join(root, "dist", "kept.txt"), "needle\n")
	writeIndexFile(t, filepath.Join(root, ".hidden", "skipped.txt"), "needle\n")
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/visible.txt")
	})
	paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}})
	if !ok {
		t.Fatal("content query must be served by the index")
	}
	// 规则 2：node_modules 不进候选。
	if slices.Contains(paths, canonical+"/node_modules/ignored.txt") {
		t.Fatalf("noise tree entered candidates: %v", paths)
	}
	// dist 不是默认忽略目录 → 必须收录（用户的同名业务目录不能被误伤）。
	if !slices.Contains(paths, canonical+"/dist/kept.txt") {
		t.Fatalf("dist must stay searchable (name-only skip is wrong): %v", paths)
	}
	// 规则 1：隐藏目录不进候选。
	if slices.Contains(paths, canonical+"/.hidden/skipped.txt") {
		t.Fatalf("hidden dir entered candidates: %v", paths)
	}
	// 显式搜索噪声目录时退回实时走查（那里不建索引）。
	if _, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical + "/node_modules", FilesOnly: true}); ok {
		t.Fatal("explicit noise root must use the live walker")
	}
}

func TestUnindexedFileRemainsContentCandidate(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "non-utf8.dat"), string([]byte{'a', 0xff, 'b'}))
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) == 1
	})
	paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"anything"}})
	if !ok || !slices.Contains(paths, canonical+"/non-utf8.dat") {
		t.Fatalf("unindexed file must be rechecked live: %v, %v", paths, ok)
	}
}

func TestBinaryFileIsNotAContentCandidate(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "binary.dat"), string([]byte{'a', 0, 'b'}))
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) == 1
	})
	paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"anything"}})
	if !ok || len(paths) != 0 {
		t.Fatalf("binary file should not be rechecked for content: %v, %v", paths, ok)
	}
}

// 条目级错误（读不了的目录/文件）不能让整次 build 失败：失败意味着索引
// 整体不发布，watcher 事件会持续触发重建（2026-11-29 实测 pod 陷入重建
// 循环，CPU 18 核满载、堆涨到 112GB）。跳过的条目仍作内容查询候选。
func TestBuildSkipsUnreadableEntries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits behave differently on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses permission bits")
	}
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "visible.txt"), "needle content\n")
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	writeIndexFile(t, filepath.Join(locked, "hidden.txt"), "needle hidden\n")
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
	// 索引必须就绪（未被一个读不了的目录掀掉）。
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) == 1 && paths[0] == canonical+"/visible.txt"
	})
}

// 索引规模预算耗尽后降级：不再收内容三元组（内存），但仍收文件名，
// 内容查询退回实时走盘（结果正确）。
func TestBuildDegradesWhenContentBudgetExhausted(t *testing.T) {
	root := t.TempDir()
	// 造一个超过内容预算的语料（预算 64MB）。
	big := strings.Repeat("needle payload line\n", 4<<20) // 约 76MB
	writeIndexFile(t, filepath.Join(root, "big.txt"), big)
	writeIndexFile(t, filepath.Join(root, "small.txt"), "needle small\n")

	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) == 2
	})
	// 降级后内容查询要么给出候选（由 rg 实时重查），要么退回实时走盘——
	// 两种都不丢结果；关键是索引仍可用（不进入重建循环）。
	paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}})
	if ok {
		for _, p := range paths {
			if p != canonical+"/big.txt" && p != canonical+"/small.txt" {
				t.Fatalf("unexpected candidate %s", p)
			}
		}
	}
}

// 隐藏目录不进索引：rg 默认不搜它们（--hidden 除外），收录了也是白占内存。
// 实测 /Users/veypi/ivec 下 .worktrees 有 19998 个文件（占可索引文件 36%）。
func TestIndexSkipsHiddenDirectories(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "visible.txt"), "needle content\n")
	writeIndexFile(t, filepath.Join(root, ".worktrees", "hidden.txt"), "needle hidden\n")
	writeIndexFile(t, filepath.Join(root, ".git", "config"), "needle git\n")

	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	// 索引里只应有 visible.txt。
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) == 1 && paths[0] == canonical+"/visible.txt"
	})
	// 内容查询也不应把隐藏目录的文件当候选。
	paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}})
	if ok {
		for _, p := range paths {
			if strings.Contains(p, "/.worktrees/") || strings.Contains(p, "/.git/") {
				t.Fatalf("hidden file entered candidates: %s", p)
			}
		}
	}
}

// --hidden 搜索必须退回实时走查：索引不收录隐藏目录，用它做候选会漏文件。
func TestIncludeHiddenFallsBackToLiveSearch(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "a.txt"), "needle\n")
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) == 1
	})
	if _, ok := s.Candidates(context.Background(), commands.FileIndexQuery{
		Root: canonical, Literals: []string{"needle"}, IncludeHidden: true,
	}); ok {
		t.Fatal("IncludeHidden query must fall back to live search (index omits hidden dirs)")
	}
}

// canonicalRootPath returns the index's canonical form of a native path
// (Windows: /c/... via protocol.NormalizeHostPath, others: absolute slash
// path). Tests must query the index with this form, not filepath.ToSlash.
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

func legacyCandidates(files map[string]*fileEntry, query commands.FileIndexQuery) ([]string, bool) {
	if query.FilesOnly {
		out := make([]string, 0, len(files))
		for name := range files {
			if indexCandidateVisible(query, name) {
				out = append(out, name)
			}
		}
		sort.Strings(out)
		return out, true
	}
	postings, paths := legacyPostings(files)
	found := make(map[string]struct{})
	for _, literal := range query.Literals {
		grams := contentGrams(literal)
		if len(grams) == 0 {
			return nil, false
		}
		var smallest []uint32
		for _, gram := range grams {
			posting := postings[gram]
			if len(posting) == 0 {
				smallest = nil
				break
			}
			if smallest == nil || len(posting) < len(smallest) {
				smallest = posting
			}
		}
		for _, id := range smallest {
			if int(id) >= len(paths) {
				continue
			}
			name := paths[id]
			entry := files[name]
			if entry == nil || !indexCandidateVisible(query, name) || !hasAllGrams(entry, grams) {
				continue
			}
			found[name] = struct{}{}
		}
	}
	for name, entry := range files {
		if entry.unindexed && indexCandidateVisible(query, name) {
			found[name] = struct{}{}
		}
	}
	out := make([]string, 0, len(found))
	for name := range found {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, true
}

func legacyPostings(files map[string]*fileEntry) (map[uint32][]uint32, []string) {
	postings := make(map[uint32][]uint32)
	var paths []string
	for name, entry := range files {
		if len(entry.grams) == 0 {
			continue
		}
		id := uint32(len(paths))
		paths = append(paths, name)
		for _, gram := range entry.grams {
			postings[gram] = append(postings[gram], id)
		}
	}
	return postings, paths
}

// TestCandidatesMatchLegacyPostingImplementation 锁定「正排扫描 == 旧倒排实现」。
func TestCandidatesMatchLegacyPostingImplementation(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "a.go"), "Alpha beta gamma\n")
	writeIndexFile(t, filepath.Join(root, "b.go"), "beta only\n")
	writeIndexFile(t, filepath.Join(root, "c.txt"), "Gamma alpha\n")
	writeIndexFile(t, filepath.Join(root, "sub", "d.go"), "alpha delta\n")
	writeIndexFile(t, filepath.Join(root, "binary.bin"), "alpha\x00beta\n")

	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) == 5
	})

	idx := s.roots[0]
	idx.mu.RLock()
	filesSnapshot := idx.files
	idx.mu.RUnlock()

	for _, literal := range []string{"alpha", "beta", "gamma", "delta", "alpha beta", "zzz"} {
		query := commands.FileIndexQuery{Root: canonical, Literals: []string{literal}}
		got, ok := s.Candidates(context.Background(), query)
		want, wantOK := legacyCandidates(filesSnapshot, query)
		if ok != wantOK {
			t.Fatalf("literal %q: ok = %v, legacy = %v", literal, ok, wantOK)
		}
		if len(got) != len(want) {
			t.Fatalf("literal %q: candidates = %v, legacy = %v", literal, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("literal %q: candidates = %v, legacy = %v", literal, got, want)
			}
		}
	}
}

// TestMultipleLiteralsUnion 锁定多 literal 的并集语义。
func TestMultipleLiteralsUnion(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "a.go"), "alpha\n")
	writeIndexFile(t, filepath.Join(root, "b.go"), "beta\n")
	writeIndexFile(t, filepath.Join(root, "c.go"), "gamma\n")

	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) == 3
	})

	paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"alpha", "gamma"}})
	if !ok || len(paths) != 2 {
		t.Fatalf("union candidates = %v, %v", paths, ok)
	}
}

// TestGramCapacityIsExact 锁定三元组切片的容量必须等于长度：
// 满额分配的底层数组不回收会让每个文件常驻一份按语料字节数算的数组
// （实测 3.3 万文件 → 1.34GB 纯浪费）。
func TestGramCapacityIsExact(t *testing.T) {
	grams := contentGrams("aaaaaaaaaaaaaaaaaaaa")
	if len(grams) == 0 {
		t.Fatal("expected grams")
	}
	if cap(grams) != len(grams) {
		t.Fatalf("capacity %d != length %d", cap(grams), len(grams))
	}
	// 重复文本：满额分配会远大于去重后的长度。
	repeated := contentGrams("the the the the the the the the the the")
	if cap(repeated) != len(repeated) {
		t.Fatalf("repeated capacity %d != length %d", cap(repeated), len(repeated))
	}
}

// TestRemoveDropsIndexedFile 锁定删除路径不残留条目。
func TestRemoveDropsIndexedFile(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "a.txt")
	writeIndexFile(t, name, "alpha content\n")
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) == 1
	})
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"alpha"}})
		if ok && len(paths) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("deleted file still returned as candidate")
}

// TestIndexKeepsDeepTreesBecauseDepthIsRelativeToSearchRoot 锁定：索引侧
// **不按深度裁剪**——深度上限相对**搜索根**（用户在 ~/aic 里搜就从 ~/aic 起算），
// 索引是按索引根预建的，按索引根裁会把深层目录整棵丢掉（2026-11-30 实测：
// 走查能搜到、索引搜不到，两侧结果不一致）。深度在查询侧按查询根判定
// （fsx/rg_index.go 的 DepthAllowed）。
func TestIndexKeepsDeepTreesBecauseDepthIsRelativeToSearchRoot(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k")
	writeIndexFile(t, filepath.Join(deep, "leaf.txt"), "needle\n")
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/a/b/c/d/e/f/g/h/i/j/k/leaf.txt")
	})
}

// 2026-11-30 实测：增量路径（watcher 事件）用另一份硬编码名单（indexSkipDirs，
// 含 dist/build/target/coverage），与 fsx 走查不一致——新建的 build/ 搜不到
// 且不留痕，501 项的大目录不受规模限制。增量必须与全量走 walkrules 同一套
// 三条规则（隐藏/忽略目录、规模限制）。
func TestIncrementalAddTreeFollowsWalkRules(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "visible.txt"), "needle\n")
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/visible.txt")
	})

	// 增量：新建 build/（用户自己的同名业务目录）→ 必须收录，不能按名字误伤。
	//
	// 直接调 addTree（watcher 事件的处理函数）：它是增量路径的本体，
	// 与 watcher 时序解耦，断言稳定。
	buildDir := filepath.Join(root, "build")
	writeIndexFile(t, filepath.Join(buildDir, "kept.txt"), "needle\n")
	rr := s.roots[0]
	rr.mu.Lock()
	added := rr.addTree(buildDir)
	rr.mu.Unlock()
	if !added {
		t.Fatal("incremental addTree failed")
	}
	if !added {
		t.Fatal("incremental addTree failed")
	}
	names, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, FilesOnly: true})
	if !ok {
		t.Fatal("file listing must be served by the index")
	}
	if !slices.Contains(names, canonical+"/build/kept.txt") {
		t.Fatalf("build/ must be indexed on incremental add (name-only skip is wrong): %v", names)
	}

	// 增量：新建 501 项目录 → 规模限制跳过（breadth），且要留痕。
	big := filepath.Join(root, "big")
	for i := 0; i < walkrules.DefaultMaxChildren+1; i++ {
		writeIndexFile(t, filepath.Join(big, fmt.Sprintf("f%d.txt", i)), "needle\n")
	}
	rr.mu.Lock()
	added = rr.addTree(big)
	rr.mu.Unlock()
	if !added {
		t.Fatal("incremental addTree failed")
	}
	names, _ = s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, FilesOnly: true})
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
		t.Fatalf("breadth skip must be recorded for the user to see: %+v", skipped)
	}
}

// 2026-11-30 实测：watcher 对新建文件常直接报**文件**路径（而非目录事件），
// apply 的单文件分支原先不做任何目录规则检查，node_modules/隐藏目录里的
// 文件绕过 addTree 直接进索引。单文件事件必须逐级守 walkrules 目录规则。
func TestIncrementalSingleFileEventFollowsWalkRules(t *testing.T) {
	root := t.TempDir()
	writeIndexFile(t, filepath.Join(root, "visible.txt"), "needle\n")
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}}, func(paths []string) bool {
		return slices.Contains(paths, canonical+"/visible.txt")
	})

	rr := s.roots[0]
	fire := func(name string) {
		t.Helper()
		writeIndexFile(t, name, "needle\n")
		if !rr.apply(map[string]struct{}{name: {}}) {
			t.Fatal("incremental apply failed")
		}
	}

	// 对照：普通子目录的单文件事件 → 收录。
	fire(filepath.Join(root, "src", "main.txt"))
	// 忽略目录 / 隐藏目录里的单文件事件 → 不收录，且留痕。
	fire(filepath.Join(root, "node_modules", "nm.txt"))
	fire(filepath.Join(root, ".secret", "h.txt"))

	names, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, FilesOnly: true})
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
