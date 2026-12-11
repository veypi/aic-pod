//go:build darwin || linux || windows

package hostfs

// view_bench_test.go 真实目录树基准（默认跳过）：
//   AIC_RG_BENCH_ROOT=/path go test ./exec/hostfs -run TestViewRgRealTreeBench -v
// 走生产同款 fileView（os.Root + 授权链），用于和 fsx 直挂 localFS 的数字对照，
// 定位 rg 慢在算法还是慢在 View 抽象层。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/veypi/aic-pod/exec/fsx"
	"github.com/veypi/aic-pod/core/protocol"
)

func TestViewRgRealTreeBench(t *testing.T) {
	root := os.Getenv("AIC_RG_BENCH_ROOT")
	if root == "" {
		t.Skip("set AIC_RG_BENCH_ROOT to run the real-tree benchmark")
	}
	pattern := os.Getenv("AIC_RG_BENCH_PATTERN")
	if pattern == "" {
		pattern = "Call deadline elapsed"
	}
	store, err := NewBytes(BytesConfig{TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	f, err := New(Config{
		Roots: []Root{{ID: "home", Name: "Home", Path: root, Default: true}},
		Bytes: store,
		Check: func(context.Context, Call, string, bool) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	caller := protocol.Caller{Subject: "owner", ConnectionID: "bench", ExpiresAt: time.Now().Add(time.Hour)}
	env := &fsx.Env{
		FS:      f.View(context.Background(), caller),
		Workdir: filepath.ToSlash(root),
		Logf:    func(format string, args ...any) { fmt.Printf("HEAVY "+format+"\n", args...) },
	}
	raw, _ := json.Marshal(map[string]any{"action": "rg", "path": filepath.ToSlash(root), "pattern": pattern, "limit": 50})
	start := time.Now()
	res, err := fsx.RunFS(context.Background(), env, raw)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("BENCH view-search root=%s elapsed=%s bytes=%d\n", root, time.Since(start).Round(time.Millisecond), len(res.Content))
}
