package fsx

// walk_policy_test.go — fs rg 的走查闸门（拒绝过宽的根 / 并发名额）与取消响应。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/veypi/vsh/commands"
)

func TestRgRefusesDeniedRoot(t *testing.T) {
	env := newTestEnv(t)
	runWrite(t, env, "/work/a.txt", "needle\n")
	runWrite(t, env, "/work/sub/b.txt", "needle\n")
	env.WalkPolicy = &commands.WalkPolicy{DeniedRoots: []string{"/work"}}

	for _, args := range []map[string]any{
		{"action": "rg", "path": "/work", "pattern": "needle"},
		{"action": "rg", "path": "/work"}, // 列举模式同样受限
	} {
		raw, _ := json.Marshal(args)
		_, err := RunFS(context.Background(), env, raw)
		if err == nil || !strings.Contains(err.Error(), "refusing to walk /work") {
			t.Fatalf("%v: want refusal, got %v", args, err)
		}
	}

	// 子目录与单文件不受影响
	if r := runFS(t, env, map[string]any{"action": "rg", "path": "/work/sub", "pattern": "needle"}); !strings.Contains(r.Content, "needle") {
		t.Fatalf("子目录搜索被误拒: %q", r.Content)
	}
	if r := runFS(t, env, map[string]any{"action": "rg", "path": "/work/a.txt", "pattern": "needle"}); !strings.Contains(r.Content, "needle") {
		t.Fatalf("单文件搜索被误拒: %q", r.Content)
	}
}

func TestRgWalkGateAcquiredAndReleased(t *testing.T) {
	env := newTestEnv(t)
	runWrite(t, env, "/work/a.txt", "needle\n")
	acquired, released := 0, 0
	env.WalkPolicy = &commands.WalkPolicy{
		Gate: func(ctx context.Context) (func(), error) {
			acquired++
			return func() { released++ }, nil
		},
	}
	runFS(t, env, map[string]any{"action": "rg", "path": "/work", "pattern": "needle"})
	if acquired != 1 || released != 1 {
		t.Fatalf("gate acquired=%d released=%d, want 1/1", acquired, released)
	}
}

func TestRgWalkGateFailureStopsSearch(t *testing.T) {
	env := newTestEnv(t)
	runWrite(t, env, "/work/a.txt", "needle\n")
	env.WalkPolicy = &commands.WalkPolicy{
		Gate: func(ctx context.Context) (func(), error) {
			return nil, fmt.Errorf("too many concurrent recursive walks")
		},
	}
	raw, _ := json.Marshal(map[string]any{"action": "rg", "path": "/work", "pattern": "needle"})
	_, err := RunFS(context.Background(), env, raw)
	if err == nil || !strings.Contains(err.Error(), "too many concurrent recursive walks") {
		t.Fatalf("want gate error, got %v", err)
	}
}

func TestRgStopsOnCanceledContext(t *testing.T) {
	env := newTestEnv(t)
	runWrite(t, env, "/work/a.txt", "needle\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	raw, _ := json.Marshal(map[string]any{"action": "rg", "path": "/work", "pattern": "needle"})
	if _, err := RunFS(ctx, env, raw); err == nil {
		t.Fatal("取消后仍完成搜索：want error")
	}
}
