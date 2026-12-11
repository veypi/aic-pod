package walkrules

import "testing"

func TestDepthAllowedIsRelativeToSearchRoot(t *testing.T) {
	c := Config{MaxDepth: 3}.Normalize()
	cases := []struct {
		rel  string
		want bool
	}{
		{"a.txt", true},
		{"a/b.txt", true},
		{"a/b/c/d.txt", true},    // 所在目录第 3 层 → 在限内
		{"a/b/c/d/e.txt", false}, // 所在目录第 4 层 → 超限
	}
	for _, tc := range cases {
		if got := c.DepthAllowed(tc.rel); got != tc.want {
			t.Fatalf("DepthAllowed(%q) = %v, want %v", tc.rel, got, tc.want)
		}
	}
}

// TestDirDecisions 规则 1/2/3 的判定与优先级。
func TestDirDecisions(t *testing.T) {
	c := Config{IgnoreDirs: []string{"node_modules"}, MaxChildren: 100, MaxDepth: 10}.Normalize()

	cases := []struct {
		name     string
		dir      string
		depth    int
		children int
		hidden   bool
		wantSkip bool
		wantWhy  Reason
	}{
		{"普通目录", "src", 1, 10, false, false, ""},
		{"隐藏目录", ".git", 1, 10, false, true, ReasonHidden},
		{"隐藏目录（--hidden 收录）", ".git", 1, 10, true, false, ""},
		{"自定义忽略目录", "node_modules", 1, 10, false, true, ReasonIgnoreDir},
		{"深度超限", "a/b/c/d/e/f/g/h/i/j/k", 11, 10, false, true, ReasonDepth},
		{"深度恰好在限", "a/b/c/d/e/f/g/h/i/j", 10, 10, false, false, ""},
		{"广度超限", "huge", 1, 101, false, true, ReasonBreadth},
		{"广度恰好在限", "ok", 1, 100, false, false, ""},
		{"隐藏优先于其它规则", ".hidden", 99, 999, false, true, ReasonHidden},
	}
	for _, tc := range cases {
		got := c.Dir(tc.dir, tc.depth, tc.children, tc.hidden)
		if got.Skip != tc.wantSkip {
			t.Fatalf("%s: skip = %v, want %v (%s)", tc.name, got.Skip, tc.wantSkip, got.Reason)
		}
		if tc.wantSkip && got.Reason != tc.wantWhy {
			t.Fatalf("%s: reason = %s, want %s", tc.name, got.Reason, tc.wantWhy)
		}
	}
}

// 默认忽略目录刻意不含 dist/build/target/coverage：这些名字常是用户自己的
// 业务目录，按名字一刀切会误伤。
func TestDefaultIgnoreDirsExcludeUserNames(t *testing.T) {
	for _, name := range []string{"dist", "build", "target", "coverage"} {
		for _, d := range DefaultIgnoreDirs {
			if d == name {
				t.Fatalf("default ignore list must not contain %q", name)
			}
		}
	}
	if len(DefaultIgnoreDirs) == 0 {
		t.Fatal("default ignore list must not be empty")
	}
}

func TestNoteSummarizes(t *testing.T) {
	if got := Note(nil); got != "" {
		t.Fatalf("empty note = %q", got)
	}
	got := Note([]Skip{
		{Path: "/a", Reason: ReasonBreadth},
		{Path: "/b", Reason: ReasonBreadth},
		{Path: "/c", Reason: ReasonDepth},
		{Path: "/d", Reason: ReasonHidden},
	})
	want := "4 directories skipped (hidden:1, breadth:2, depth:1)"
	if got != want {
		t.Fatalf("note = %q, want %q", got, want)
	}
	one := Note([]Skip{{Path: "/a", Reason: ReasonIgnoreDir}})
	if one != "1 directory skipped (ignore-dir:1)" {
		t.Fatalf("note = %q", one)
	}
}

// Scale 只看规模（子节点数/深度），与目录名无关。
func TestScaleChecksSizeOnly(t *testing.T) {
	c := Config{MaxChildren: 100, MaxDepth: 10}.Normalize()
	if got := c.Scale(1, 101); !got.Skip || got.Reason != ReasonBreadth {
		t.Fatalf("breadth decision = %+v", got)
	}
	if got := c.Scale(1, 100); got.Skip {
		t.Fatalf("breadth decision = %+v", got)
	}
	if got := c.Scale(11, 1); !got.Skip || got.Reason != ReasonDepth {
		t.Fatalf("depth decision = %+v", got)
	}
	if got := c.Scale(10, 1); got.Skip {
		t.Fatalf("depth decision = %+v", got)
	}
	// 规模判定不受目录名影响（空名字也不会被当成隐藏/忽略目录）。
	if got := c.Scale(1, 10); got.Skip {
		t.Fatalf("empty name must not be judged by name rules: %+v", got)
	}
}

// Normalize 补齐缺省：零值 Config 也要有可用口径。
func TestNormalizeFillsDefaults(t *testing.T) {
	c := Config{}.Normalize()
	if c.MaxChildren != DefaultMaxChildren || c.MaxDepth != DefaultMaxDepth {
		t.Fatalf("defaults = %d/%d", c.MaxChildren, c.MaxDepth)
	}
	if len(c.IgnoreDirs) != len(DefaultIgnoreDirs) {
		t.Fatalf("ignore dirs = %v", c.IgnoreDirs)
	}
	if got := c.Dir("node_modules", 1, 5, false); !got.Skip || got.Reason != ReasonIgnoreDir {
		t.Fatalf("node_modules decision = %+v", got)
	}
}
