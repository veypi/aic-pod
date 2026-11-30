package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/veypi/aic-pod/libs/indexer"
	"github.com/veypi/aic-pod/libs/walkrules"
	"github.com/veypi/aic-pod/protocol"
	"github.com/veypi/vsh/commands"
)

// TestIndexAndWalkShareSkipRules 锁住「走查与索引同一套规则」。
//
// 两侧口径必须一致：索引的候选集若是走查集的子集，用索引加速时就会漏结果
// （2026-11-29 实测：vhtml/dist 里 3 个文件因两侧口径不一致而漏掉）。
func TestIndexAndWalkShareSkipRules(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		name := filepath.Join(root, rel)
		os.MkdirAll(filepath.Dir(name), 0o755)
		os.WriteFile(name, []byte(content), 0o644)
	}
	write("visible.txt", "needle\n")
	write("node_modules/pkg.txt", "needle\n")
	write("dist/kept.txt", "needle\n")
	write(".hidden/h.txt", "needle\n")

	rules := walkrules.Config{}.Normalize()
	s, err := indexer.New(indexer.Config{Roots: []string{root}, Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := root
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}})
		if ok && slices.Contains(paths, canonical+"/visible.txt") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	paths, ok := s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"needle"}})
	if !ok {
		t.Fatal("index must serve the query")
	}
	// 与走查同口径：node_modules 与隐藏目录不进候选；dist 进候选。
	if slices.Contains(paths, canonical+"/node_modules/pkg.txt") {
		t.Fatalf("ignore-dir entered candidates: %v", paths)
	}
	if slices.Contains(paths, canonical+"/.hidden/h.txt") {
		t.Fatalf("hidden dir entered candidates: %v", paths)
	}
	if !slices.Contains(paths, canonical+"/dist/kept.txt") {
		t.Fatalf("dist must stay searchable: %v", paths)
	}
	// 跳过记录：搜索结果要能留痕（用户得知道「那里没搜」）。
	skipped := s.SkippedDirs(canonical)
	reasons := map[walkrules.Reason]int{}
	for _, skip := range skipped {
		reasons[skip.Reason]++
	}
	if reasons[walkrules.ReasonHidden] == 0 {
		t.Fatalf("hidden skip not recorded: %+v", skipped)
	}
	if reasons[walkrules.ReasonIgnoreDir] == 0 {
		t.Fatalf("ignore-dir skip not recorded: %+v", skipped)
	}
}

//  1. 隐藏目录（.xxx）
//  2. 自定义忽略目录（node_modules/…；**不含** dist——用户的同名业务目录
//     不能被误伤）
//  3. 规模限制（子节点数 / 递归深度）
//
// 被跳过的目录必须留痕（note）：用户得知道「那里没搜」。
func TestWalkRulesSkipAndNote(t *testing.T) {
	root := t.TempDir()
	// 规则 1：隐藏目录
	os.MkdirAll(filepath.Join(root, ".hidden"), 0o755)
	os.WriteFile(filepath.Join(root, ".hidden", "h.txt"), []byte("needle\n"), 0o644)
	// 规则 2：自定义忽略目录
	os.MkdirAll(filepath.Join(root, "node_modules", "pkg"), 0o755)
	os.WriteFile(filepath.Join(root, "node_modules", "pkg", "n.txt"), []byte("needle\n"), 0o644)
	// dist：不在默认忽略清单 → 必须被搜到（用户的同名业务目录）
	os.MkdirAll(filepath.Join(root, "dist"), 0o755)
	os.WriteFile(filepath.Join(root, "dist", "d.txt"), []byte("needle\n"), 0o644)
	// 规则 3：广度超限（120 个子项 > 上限 50）
	wide := filepath.Join(root, "wide")
	os.MkdirAll(wide, 0o755)
	for i := 0; i < 120; i++ {
		name := filepath.Join(wide, "f"+strconv.Itoa(i)+".txt")
		os.WriteFile(name, []byte("needle\n"), 0o644)
	}
	// 规则 3：深度超限（4 层 > 上限 3）
	deep := root
	for i := 0; i < 4; i++ {
		deep = filepath.Join(deep, "lvl")
	}
	os.MkdirAll(deep, 0o755)
	os.WriteFile(filepath.Join(deep, "x.txt"), []byte("needle\n"), 0o644)
	// 普通文件
	os.WriteFile(filepath.Join(root, "visible.txt"), []byte("needle\n"), 0o644)

	t.Setenv("HOME", t.TempDir())
	c := New(Options{
		Key: "host_1.1.secret.owner", WorkDir: root, NoSandbox: true, IndexDisabled: true,
		WalkRules: walkrules.Config{MaxChildren: 50, MaxDepth: 3},
	})
	c.hostID = "host_1"
	c.uid = "owner"
	c.kTool = "test-key"
	c.sessionRoot = t.TempDir()
	if c.initErr != nil {
		t.Fatal(c.initErr)
	}
	defer c.Close()

	args, _ := json.Marshal(map[string]any{"path": root, "pattern": "needle"})
	value, err := c.handleFS(context.Background(), protocol.Caller{Subject: "owner", Origin: "s1"}, &protocol.FSInvocation{
		Method: "text", Action: "rg", Args: args,
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(value)
	out := string(encoded)
	if !strings.Contains(out, "visible.txt") {
		t.Fatalf("visible file missing: %s", out)
	}
	if !strings.Contains(out, "dist/d.txt") {
		t.Fatalf("dist must stay searchable (name-only skip is wrong): %s", out)
	}
	for _, unwanted := range []string{".hidden/h.txt", "node_modules/pkg/n.txt", "wide/f0.txt", "lvl/lvl/lvl/lvl/x.txt"} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("skipped file %s must not appear: %s", unwanted, out)
		}
	}
	// 留痕：三类原因都要报出来。
	for _, want := range []string{"hidden:1", "ignore-dir:1", "breadth:1", "depth:1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("note missing %q: %s", want, out)
		}
	}
}
