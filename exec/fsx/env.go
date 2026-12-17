package fsx

// env.go 是 fsx（fs 工具薄层，自 vcore 移植，cloud/host 共用）的执行
// 环境：全部文件操作经 FS（cloud = QuotaFS 包装的 vfs.FS；host = hostfs
// View）；路径经 Resolve 归一（+jail 由调用方实现）；权限经 Gate（vbox
// 规则表门，cloud 接 CloudFSRules，host 接 permissionState vbox 快照）。read/ls/rg
// 开放（读默认放行由规则表保证）；write/edit 出区由 Gate 拒绝并引导 grant fs。

import (
	"context"
	"path"
	"runtime"
	"strings"

	"github.com/veypi/aic-pod/core/protocol"
	"github.com/veypi/aic-pod/exec/walkrules"
	"github.com/veypi/vfs"
)

// WalkPolicy 约束 fsx 的递归走查（rg 内容搜索与文件列举）：拒绝过宽的根、
// 限制并发名额。nil = 不限制。
//
// 这是 pod 自己的资源保护，不是 vsh 的授权：vsh 的 commands.WalkPolicy 只剩
// 并发闸门，能读什么由 FS 规则表决定。
type WalkPolicy struct {
	// Gate 发放并发走查名额：拿到名额返回非 nil 的 release（调用方必须调用
	// 一次），拿不到返回错误。nil = 不限制并发。
	Gate func(ctx context.Context) (release func(), err error)

	// DeniedRoots 拒绝以这些根发起的递归走查（规范化后精确匹配；它们的子目录
	// 不受影响）。nil / 空 = 不拒绝。
	DeniedRoots []string
}

// Denies 报告以 root 为根的递归走查是否被拒绝。
func (p *WalkPolicy) Denies(root string) bool {
	if p == nil || len(p.DeniedRoots) == 0 || root == "" {
		return false
	}
	cleaned := path.Clean(root)
	for _, denied := range p.DeniedRoots {
		if strings.TrimSpace(denied) == "" {
			continue
		}
		candidate := path.Clean(denied)
		if candidate == cleaned {
			return true
		}
		if runtime.GOOS == "windows" && strings.EqualFold(candidate, cleaned) {
			return true
		}
	}
	return false
}

// Env 是 fsx 薄层环境（自 vcore.Env 收敛：剥除 VirtualRoot/Roots/ProtectRoots/
// Fetcher/Tasks/Vars——cloud-only，那些职责由引擎/glue 与调用方承接）。
type Env struct {
	// FS 是文件操作目标（vfs.FS：绝对虚拟路径；调用方包 QuotaFS 或 hostfs View）。
	FS vfs.FS
	// Workdir 是缺省基准目录（ls/rg 省略 path 时的缺省值）。
	Workdir string
	// ImageData 为 true 时图片 read 经 image_data（data URI）返回；
	// false（cloud）时返回 image_path（§2.2 图片标准）。
	ImageData bool
	// Gate 是权限门：op 形如 "fs write"；write=true 查写权限。
	// 由调用方接 vbox 规则表（出区返回可读错误引导 grant fs）；nil = 全放行。
	Gate func(op, abs string, write bool) error
	// VirtualRoot 为 true 时 FS 根 "/" 是虚拟挂载列表（host windows 盘符根，
	// ls/rg 根目录特判）；cloud 恒 false。
	VirtualRoot bool
	// Resolve 把调用路径归一为 FS 内绝对路径（jail 由调用方实现：
	// 越界返回错误）；nil = 词法绝对化（相对 → Workdir 下）。
	ResolveFunc func(p string) (string, error)
	// Rules 是目录遍历的跳过规则（隐藏目录、自定义忽略目录、规模限制）。
	// 零值 = 用库内缺省。
	Rules walkrules.Config
	// WalkPolicy 约束递归走查（rg 内容搜索与文件列举）：拒绝过宽的根、
	// 限制并发名额。nil = 不限制。
	WalkPolicy *WalkPolicy
	// Logf 接收重活观测行（扫描文件数或耗时超阈值）；nil = 不记录。
	Logf func(format string, args ...any)
}

// acquireWalk 在递归走查前应用 WalkPolicy：拒绝过宽的根、申请并发名额。
// 单文件目标不受约束，直接放行。返回的 release 必须调用。
func (e *Env) acquireWalk(ctx context.Context, abs string) (func(), error) {
	noop := func() {}
	if e.WalkPolicy == nil {
		return noop, nil
	}
	if info, err := e.FS.Stat(abs); err == nil && !info.IsDir() {
		return noop, nil
	}
	if e.WalkPolicy.Denies(abs) {
		return nil, fsErr("rg", "refusing to walk %s: too broad for this host; narrow the path", abs)
	}
	if e.WalkPolicy.Gate == nil {
		return noop, nil
	}
	release, err := e.WalkPolicy.Gate(ctx)
	if err != nil {
		return nil, fsErr("rg", "%v", err)
	}
	if release == nil {
		return noop, nil
	}
	return release, nil
}

// walkRules 返回归一化后的遍历规则（零值 → 库内缺省）。
func (e *Env) walkRules() walkrules.Config {
	return e.Rules.Normalize()
}

// Resolve 归一路径（相对 → Workdir 下；词法 clean；委托 ResolveFunc）。
func (e *Env) Resolve(p string) (string, error) {
	return e.resolve(p, runtime.GOOS == "windows")
}

// resolve 是 Resolve 的参数化版本（windows 由调用方注入，便于跨平台单测）：
// Windows 下先按 protocol.NormalizeHostPath 把盘符形（C:、C:/…、C:\…）收口为
// 规范形 /c/…——盘符形本身是绝对路径，不收口就会被当成相对名拼到 Workdir 下。
// 2026-10-07 win 实测：fs ls C:/Users/v → 路径被拼成 "…/ivec/C:/Users/v"，
// 再到 hostfs 切段时留下 "C:" 段 → invalid_argument: Invalid path segment。
func (e *Env) resolve(p string, windows bool) (string, error) {
	if windows {
		p = protocol.NormalizeHostPath(p)
	}
	if e.ResolveFunc != nil {
		return e.ResolveFunc(p)
	}
	if !strings.HasPrefix(p, "/") {
		base := e.Workdir
		if base == "" {
			base = "/"
		}
		p = path.Join(base, p)
	}
	return path.Clean(p), nil
}

// CheckPolicy 规则表门：op 形如 "fs write"（仅进错误文案，判定只看 abs 与
// write）。曾是 CheckPath + CheckPolicy 双判——读向两次同参同结果（冗余），
// 写向两次参数不同（CheckPath 恒传 write=false，权威判定在第二次 write=true）；
// Gate 无副作用（快照 + 匹配器纯函数），故收口为单次调用（2026-10-20 评审）。
func (e *Env) CheckPolicy(op, abs string, write bool) error {
	if e.Gate == nil {
		return nil
	}
	return e.Gate(op, abs, write)
}

// fsErr 定义在 result.go（移植沿用）。
