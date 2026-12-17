package fsx

// rg_bench_test.go 真实目录树基准（默认跳过）：AIC_RG_BENCH_ROOT=<目录> go test ./exec/fsx -run TestRgRealTreeBench -v
// 用于定位 rg 在真实大树上的耗时分布，不属于常规回归。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/veypi/vfs"
)

func TestRgRealTreeBench(t *testing.T) {
	root := os.Getenv("AIC_RG_BENCH_ROOT")
	if root == "" {
		t.Skip("set AIC_RG_BENCH_ROOT to run the real-tree benchmark")
	}
	pattern := os.Getenv("AIC_RG_BENCH_PATTERN")
	if pattern == "" {
		pattern = "Call deadline elapsed"
	}
	backing, err := vfs.Open(context.Background(), vfs.Config{Backend: vfs.BackendLocal, Local: vfs.LocalConfig{Root: root}})
	if err != nil {
		t.Fatal(err)
	}
	defer backing.Close()
	env := &Env{
		FS:      backing,
		Workdir: "/",
		Logf:    func(format string, args ...any) { fmt.Printf("HEAVY "+format+"\n", args...) },
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"files", map[string]any{"action": "rg", "path": "/", "limit": 200}},
		{"search", map[string]any{"action": "rg", "path": "/", "pattern": pattern, "limit": 50}},
	} {
		raw, _ := json.Marshal(tc.args)
		start := time.Now()
		res, err := RunFS(context.Background(), env, raw)
		el := time.Since(start)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		fmt.Printf("BENCH %s root=%s elapsed=%s bytes=%d note=%v\n", tc.name, root, el, len(res.Content), res.Attrs["note"])
	}
}
