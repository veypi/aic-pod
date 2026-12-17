package host

// 进程内递归走查的闸门：fs rg 与 exec 的 rg / grep -r / find / du 都在 pod 进程内
// 执行，读遍整棵子树并大量分配内存，GC 会把 pod 自己的 CPU 铺满所有核。
// 2026-12-08 实测：4 条并发整家目录搜索 ≈ 10 核（活动监视器里 aic-backend 911%）。
// 两个闸门：拒绝以家目录及其祖先为根的走查（fsx 侧）；并发走查数封顶（fsx 与 exec 共用）。

import (
	"context"
	"fmt"
	"os"
	"path"
	"time"

	"github.com/veypi/aic-pod/exec/fsx"
)

const (
	// maxConcurrentWalks 是同时进行的递归走查上限。
	maxConcurrentWalks = 2
	// walkGateWait 是排队等名额的上限，超时报错而不是无限等（嵌套走查不会死锁）。
	walkGateWait = 30 * time.Second
	// heavyExecLogDuration：exec 跑超过这个时长就记一行日志（耗时 + 脚本开头）。
	heavyExecLogDuration = 10 * time.Second
)

// walkGate 发放并发走查名额。
type walkGate struct{ slots chan struct{} }

func newWalkGate(n int) *walkGate { return &walkGate{slots: make(chan struct{}, n)} }

func (g *walkGate) acquire(ctx context.Context) (func(), error) {
	timer := time.NewTimer(walkGateWait)
	defer timer.Stop()
	select {
	case g.slots <- struct{}{}:
		return func() { <-g.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, fmt.Errorf("too many concurrent recursive walks (limit %d); retry or narrow the path", cap(g.slots))
	}
}

// broadWalkRoots 返回拒绝走查的根：家目录及其所有祖先（含 "/"，Windows 下含盘符根）。
// 家目录级走查要读遍 Library / 缓存 / 依赖树，收益极低、代价极高；子目录不受影响。
func broadWalkRoots() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return []string{"/"}
	}
	dir := hostCanonical(home)
	roots := []string{}
	for {
		roots = append(roots, dir)
		parent := path.Dir(dir)
		if parent == dir {
			return roots
		}
		dir = parent
	}
}

// newWalkPolicy 组装 pod 的走查策略（fs rg 与 exec 共用同一份闸门）。
// DeniedRoots 只作用于 fsx（fs 工具）；vsh 的 commands.WalkPolicy 只剩并发 Gate。
func newWalkPolicy() *fsx.WalkPolicy {
	gate := newWalkGate(maxConcurrentWalks)
	return &fsx.WalkPolicy{
		Gate:        gate.acquire,
		DeniedRoots: broadWalkRoots(),
	}
}
