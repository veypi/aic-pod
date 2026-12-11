package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/veypi/aic-pod/core/protocol"
	"github.com/veypi/aic-pod/exec/walkrules"
)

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
		Key: "host_1.1.secret.owner", WorkDir: root, NoSandbox: true,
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
