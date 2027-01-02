package execution

import (
	"context"
	"errors"
	"fmt"
	"io"
	stdfs "io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
	"github.com/veypi/vbox"
	"github.com/veypi/vfs"
	gbfs "github.com/veypi/vsh/fs"
)

// ErrRuleDenied 规则表拒绝（报错文案引导 grant——v4 正交化：不审批、硬拒）。
var ErrRuleDenied = errors.New("path denied by rule table")

// ErrOutsideJail 用户根 jail 硬约束拒绝（cloud：/u/{uid} 之外无配置通道）。
var ErrOutsideJail = errors.New("path outside user root (jail)")

// ErrUnsupportedOp UFS 不支持的操作（symlink/hardlink/chmod/chown——UFS 无
// 符号链接与权限位 API；验收 8：可执行位不持久化，工具描述引导 bash x.sh）。
var ErrUnsupportedOp = errors.New("operation unsupported on UFS backing")

// UFSAdapterConfig 是 ufsAdapter 的装配参数（cloud 与 host 共用同一适配器
// 核心：vfs.FS backing + vbox 规则表门 + 可选 jail + 可选内存层前缀）。
type UFSAdapterConfig struct {
	// Backing vfs.FS 直通（cloud 调用方已包 QuotaFS——配额闸门在 backing 层）。
	Backing vfs.FS
	// NewFilePerm 是新建文件经 CreateContext 落盘的权限位（backing 无 Chmod
	// 时由它决定；0 = 交给 backing 默认）。cloud UFS 不持久化执行位，固定 0644。
	NewFilePerm stdfs.FileMode
	// Rules 规则表快照源：每次 IO 取当次值（grant temp 动态行即时生效）。
	// nil = 不挂规则表（仅测试）。
	Rules func() vbox.FSRuleSet
	// WorkingDir 可选初始 cwd。host 会同时返回它给引擎；配置错误时只允许
	// 这个目录的启动元数据，文件内容与其他路径仍由 Err fail-closed。
	WorkingDir string
	// NormalizePath is supplied only by an OS backing; logical UFS paths stay logical.
	NormalizePath func(string, bool) string
	// JailRoots jail 根集（cloud = /u/{uid} + /skills + /public）：代码硬约束，规则表管不到
	// 界外——界外路径即使写入规则行也不生效。空 = 不启用（host）。cwd = 首根。
	JailRoots []string
	// MemPrefixes 内存层前缀集（cloud = /dev /proc）：伪系统目录，
	// per-exec 内存层，用完即弃，UFS 零污染（红线）。
	MemPrefixes []string
	// MemMaxBytes 是内存层单次执行可占用的最大总字节数（防内存层 OOM 宿主
	// 进程）；<=0 使用 DefaultMemMaxBytes。
	MemMaxBytes int64
	// Aliases 路径别名重定向（cloud = /tmp → 会话空间 tmp）：命中前缀的
	// 路径在 resolve 期改写为目标，后续走 backing + 规则表门，与真实
	// 目录同语义（跨 exec 持久、过配额闸门、随会话目录清理）。
	// 目标必须落在 jail 根内且被便利 rw 根覆盖，否则门会拒。
	Aliases map[string]string
	// SysFiles 合成只读系统文件（cloud = /etc/passwd、/etc/group）：jail 与
	// 规则表之外的**唯一显式读例外**——命中路径的读与元数据直接由本层
	// 合成内容作答（不进 backing、不落盘），写仍照旧走 gate 硬拒。
	// 存在理由：内建命令的身份解析（ls -l 的用户/组名、~user 展开）按设计
	// 去读 /etc/passwd 与 /etc/group，这是软失败调用——没有这层例外时每次
	// 都产生一条越界拒绝回显（噪声，用户可见），且身份永远解析不出来。
	// 虚拟计算机的身份属于平台（不是宿主机的 /etc），因此由调用方合成。
	SysFiles map[string][]byte
}

// ufsAdapter 把 vfs.FS 适配为引擎 gbfs.FileSystem，并在进程内执行
// canonicalize-then-check 的 vbox 规则表门（唯一进程内路径权威）。
type ufsAdapter struct {
	backing       vfs.FS
	newFilePerm   stdfs.FileMode
	rules         func() vbox.FSRuleSet
	normalizePath func(string, bool) string
	jails         []string
	mem           memLayerFS
	memPrefix     []string
	aliases       map[string]string
	sysFiles      map[string][]byte
	mu            sync.Mutex
	cwd           string
}

// NewUFSAdapter 构造适配器并初始化所属的内存目录。
func NewUFSAdapter(cfg UFSAdapterConfig) (gbfs.FileSystem, error) {
	if cfg.Backing == nil {
		return nil, fmt.Errorf("vsh glue: ufs backing required")
	}
	a := &ufsAdapter{
		backing:       cfg.Backing,
		newFilePerm:   cfg.NewFilePerm,
		rules:         cfg.Rules,
		normalizePath: cfg.NormalizePath,
		mem:           newMemQuotaFS(gbfs.NewMemory(), cfg.MemMaxBytes),
		memPrefix:     cfg.MemPrefixes,
		aliases:       cfg.Aliases,
		sysFiles:      cfg.SysFiles,
		cwd:           "/",
	}
	for _, j := range cfg.JailRoots {
		if j = strings.TrimSuffix(j, "/"); j != "" {
			a.jails = append(a.jails, j)
		}
	}
	if len(a.jails) > 0 {
		a.cwd = a.jails[0]
	}
	if cfg.WorkingDir != "" {
		a.cwd = gbfs.Clean(cfg.WorkingDir)
	}
	for _, dir := range cfg.MemPrefixes {
		if err := a.mem.MkdirAll(context.Background(), dir, 0755); err != nil {
			return nil, err
		}
	}
	for _, target := range cfg.Aliases {
		// 别名目标初始化（平台初始化动作，与 UserRoot 同级直写 backing）。
		if err := cfg.Backing.MkdirAll(target, 0o755); err != nil {
			return nil, fmt.Errorf("vsh glue: init alias target %s: %w", target, err)
		}
	}

	return a, nil
}

// resolve 把引擎传入路径（可相对）归一为绝对逻辑路径（posix 语义），
// 末尾应用别名重定向（/tmp → 会话空间；目标自身不会再命中别名前缀）。
func (a *ufsAdapter) resolve(name string) string {
	if name == "" {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.cwd
	}
	if !strings.HasPrefix(name, "/") {
		a.mu.Lock()
		name = a.cwd + "/" + name
		a.mu.Unlock()
	}
	return ApplyAlias(gbfs.Clean(name), a.aliases)
}

// isMem 判定路径是否路由进内存层。
func (a *ufsAdapter) isMem(abs string) bool {
	for _, p := range a.memPrefix {
		if abs == p || strings.HasPrefix(abs, p+"/") {
			return true
		}
	}
	return false
}

// sysFileData 取合成只读系统文件内容（UFSAdapterConfig.SysFiles：jail 与
// 规则表之外的唯一显式读例外；命中 = 内容由本层作答）。
func (a *ufsAdapter) sysFileData(abs string) ([]byte, bool) {
	data, ok := a.sysFiles[abs]
	return data, ok
}

// resolveMemSymlinks 解析内存层路径中的 symlink（F4，2026-09-24 实测修复：
// 内存层 symlink 指向 backing（如 /tmp/link -> /u/x）时，原实现按词法前缀
// 路由进内存层——写落影子子树返回假成功、读真实目标失败，静默误导）。
// 改为先 follow 后路由：逃逸出内存层前缀的路径由调用方改走 backing +
// 规则表门（读拿到真实内容 / 写 ro 区被门拒，与 host 侧同一语义）。
//
// followFinal=false = 不解析末段（unlink/rename/lstat/readlink 语义作用于
// 链接本身）。仅在 isMem(abs) 时有意义；其他路径原样返回。
// 解析只发生在内存层（cloud backing = UFS 无 symlink；host 无内存层）。
func (a *ufsAdapter) resolveMemSymlinks(ctx context.Context, abs string, followFinal bool) string {
	if !a.isMem(abs) {
		return abs
	}
	cur := abs
	for depth := 0; depth < 8; depth++ {
		parts := strings.Split(strings.TrimPrefix(cur, "/"), "/")
		last := len(parts) - 1
		prefix := ""
		rebased := false
		for i, p := range parts {
			prefix += "/" + p
			if i == last && !followFinal {
				break
			}
			fi, err := a.mem.Lstat(ctx, prefix)
			if err != nil {
				break // 尾部不存在：剩余段词法保留（创建语义由各层自理）
			}
			if fi.Mode()&stdfs.ModeSymlink == 0 {
				continue
			}
			target, err := a.mem.Readlink(ctx, prefix)
			if err != nil {
				break
			}
			if !strings.HasPrefix(target, "/") {
				target = gbfs.Clean(path.Dir(prefix) + "/" + target)
			}
			if i < last {
				target = strings.TrimSuffix(target, "/") + "/" + strings.Join(parts[i+1:], "/")
			}
			cur = gbfs.Clean(target)
			rebased = true
			break
		}
		if !rebased {
			break
		}
		if !a.isMem(cur) {
			break // 逃逸出内存层：backing 无 symlink，解析到此为止
		}
	}
	return cur
}

// fileOpName 是 vbox.FileOp 的日志/错误文案（vbox 未暴露 String）。
func fileOpName(op vbox.FileOp) string {
	if op == vbox.OpWrite {
		return "write"
	}
	return "read"
}

// gate 进程内路径权威：jail 硬约束 → vbox 规则表（首命中生效）。
// noFollow = unlink/rename 语义（作用于链接本身，不跟随末段）。
func (a *ufsAdapter) gate(abs string, op vbox.FileOp, noFollow bool) error {
	return a.gatePath(abs, op, noFollow, false)
}

// gateResolved 判定一条「后端已解析并固定」的路径：不再二次归一化。
// The host backend has already resolved and pinned this path. Do not resolve
// it a second time through a concurrently changed pathname before evaluating.
func (a *ufsAdapter) gateResolved(abs string, op vbox.FileOp) error {
	return a.gatePath(abs, op, false, true)
}

// gatePath 是 gate / gateResolved 的共同判定：jail 硬约束 → vbox 规则表
// （首命中生效）。两处只差一步：
//   - resolved=false：普通路径，判定前按 noFollow 语义归一化（host 侧的
//     canonicalize-then-check；cloud 侧逻辑路径不变）。
//   - resolved=true：路径已由后端解析并固定（见 gateResolved），不再归一化。
func (a *ufsAdapter) gatePath(abs string, op vbox.FileOp, noFollow, resolved bool) error {
	if !a.inJail(abs) {
		return &stdfs.PathError{Op: fileOpName(op), Path: abs, Err: fmt.Errorf("%w: %s (cloud file access is limited to %s)", ErrOutsideJail, abs, strings.Join(a.jails, " "))}
	}
	if a.rules == nil {
		return nil
	}
	target := abs
	if !resolved && a.normalizePath != nil {
		target = a.normalizePath(abs, noFollow)
	}
	d := a.rules().MatchPath(target, op)
	if !d.Allow {
		return &stdfs.PathError{Op: fileOpName(op), Path: abs, Err: fmt.Errorf("%w: %s", ErrRuleDenied, ruleDeniedText(abs, d.Reason))}
	}
	return nil
}

// ruleDeniedText 规则表拒绝的报错正文：动态行（Resolve）给了 Reason 就用它
// （只有回调知道真实情形，如「公开包不可写且 grant 不可授」与「我的私有包写需
// grant」的区别——对公开包给「请 grant」是错误指引）；静态行沿用统一文案。
func ruleDeniedText(abs, reason string) string {
	if reason != "" {
		return reason
	}
	return fmt.Sprintf("%s (hard boundary; to access it, run \"grant fs %s\")", abs, abs)
}

// gateMeta 元数据读的 jail 放宽（2026-09-24 实测修复；2026-10-05 补 jail 根本身）：
// 内建命令的祖先链走访（mkdir -p 从 / 逐级 Stat、cd/ls 的符号链接解析）会读到
// jail 根的祖先（/、/u）与 jail 根本身（/skills）——只放行这两类的
// Stat/Lstat/Realpath（存在性元数据不泄露内容）；Open/ReadDir/OpenFile 仍走
// gate 严格判定（ReadDir("/") 会泄露用户列表、ReadDir("/skills") 会泄露他
// 人私有包，均不放行）。
//
// 为什么需要 jail 根本身：vsh 对 lstat 语义（`ls <dir>` / `stat <dir>` 无尾斜杠）
// 会 Realpath 其父目录做符号链接解析——`ls /skills/{id}` 的父是 jail 根
// `/skills`，若此处按规则表 deny 即整条命令失败。jail 根是收容边界，元数据
// 可遍历是正确语义。
func (a *ufsAdapter) gateMeta(abs string) error {
	if a.rules != nil && abs == a.cwd && a.rules().Err != nil {
		// vsh 初始化要 Chdir/Stat 当前工作目录；只允许这一项元数据，
		// 不开放文件内容、目录列表或任何其他路径。
		return nil
	}
	if !a.inJail(abs) {
		for _, j := range a.jails {
			if strings.HasPrefix(j, abs+"/") {
				return nil // 某 jail 根的祖先：元数据放行
			}
		}
		if abs == "/" {
			return nil
		}
		return &stdfs.PathError{Op: "read", Path: abs, Err: fmt.Errorf("%w: %s (cloud file access is limited to %s)", ErrOutsideJail, abs, strings.Join(a.jails, " "))}
	}
	// jail 根本身：元数据放行（列目录/读内容仍走 gate）。
	for _, j := range a.jails {
		if abs == j {
			return nil
		}
	}
	return a.gate(abs, vbox.OpRead, false)
}

// inJail 报告绝对路径是否落在任一 jail 根之下（无 jail = 全放行，host 形态）。
func (a *ufsAdapter) inJail(abs string) bool {
	if len(a.jails) == 0 {
		return true
	}
	return protocol.WithinRoots(abs, a.jails)
}

// --- gbfs.FileSystem 实现 ---

func (a *ufsAdapter) Open(ctx context.Context, name string) (gbfs.File, error) {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, true)
	if data, ok := a.sysFileData(abs); ok {
		return newSysFile(abs, data), nil
	}
	if a.isMem(abs) {
		return a.mem.Open(ctx, abs)
	}
	if err := a.gate(abs, vbox.OpRead, false); err != nil {
		return nil, err
	}
	if native, ok := a.backing.(checkedOpener); ok {
		return native.OpenChecked(abs, os.O_RDONLY, 0, a.gateResolved)
	}
	f, err := a.backing.OpenContext(ctx, abs)
	if err != nil {
		return nil, err
	}
	return roFile{File: f, name: abs}, nil
}

func (a *ufsAdapter) OpenFile(ctx context.Context, name string, flag int, perm stdfs.FileMode) (gbfs.File, error) {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, true)
	writeIntent := flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0
	if data, ok := a.sysFileData(abs); ok && !writeIntent {
		return newSysFile(abs, data), nil
	}
	if a.isMem(abs) {
		return a.mem.OpenFile(ctx, abs, flag, perm)
	}
	op := vbox.OpRead
	if writeIntent {
		op = vbox.OpWrite
	}
	if err := a.gate(abs, op, false); err != nil {
		return nil, err
	}
	if native, ok := a.backing.(checkedOpener); ok {
		return native.OpenChecked(abs, flag, perm, a.gateResolved)
	}
	if !writeIntent {
		f, err := a.backing.OpenContext(ctx, abs)
		if err != nil {
			return nil, err
		}
		return roFile{File: f, name: abs}, nil
	}
	switch {
	case flag&os.O_APPEND != 0 || flag&(os.O_CREATE|os.O_TRUNC) == 0:
		// append / 纯 O_WRONLY 已存在文件：vfs.FS 无 OpenFile 旗帜，OpenContext
		// 返回只读句柄——读改写回退：装载现有内容，内存缓冲写，Close 时
		// 整写回（shell 追加/改写语义足够；并发 append 原子性不保证，记录在案）。
		return newBufferedWriteFile(ctx, a.backing, abs, flag&os.O_APPEND != 0)
	case flag&(os.O_CREATE|os.O_TRUNC) != 0:
		// CreateContext = 创建或截断，Close 成功才发布（暂存内容不外泄）。
		// 新建文件的权限位：NewFilePerm 优先；请求执行位且 backing 支持
		// Chmod 时补 Chmod（host OS 可持久化执行位——脚本 chmod +x 生效）。
		// cloud UFS 无权限位模型——可执行位不持久化（验收 8：Stat 不带 x 位
		// → ./x.sh 不可执行，工具描述引导 bash x.sh）。
		_, statErr := a.backing.Stat(abs)
		options := vfs.WriteOptions{}
		if statErr != nil && a.newFilePerm != 0 {
			options.Perm = a.newFilePerm
		}
		handle, err := a.backing.CreateContext(ctx, abs, options)
		if err != nil {
			return nil, err
		}
		if statErr != nil && perm&0o111 != 0 {
			if ch, ok := a.backing.(interface {
				Chmod(string, stdfs.FileMode) error
			}); ok {
				_ = ch.Chmod(abs, perm)
			}
		}
		return &stagedFile{StagedFile: handle, name: abs}, nil
	default:
		return nil, &stdfs.PathError{Op: "open", Path: abs, Err: ErrUnsupportedOp}
	}
}

func (a *ufsAdapter) Stat(ctx context.Context, name string) (stdfs.FileInfo, error) {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, true)
	if data, ok := a.sysFileData(abs); ok {
		return synthFileInfo{name: abs, size: int64(len(data)), mtime: sysFileModTime}, nil
	}
	if a.isMem(abs) {
		return a.mem.Stat(ctx, abs)
	}
	if err := a.gateMeta(abs); err != nil {
		return nil, err
	}
	return a.backing.Stat(abs)
}

func (a *ufsAdapter) Lstat(ctx context.Context, name string) (stdfs.FileInfo, error) {
	abs := a.resolve(name)
	if data, ok := a.sysFileData(abs); ok {
		return synthFileInfo{name: abs, size: int64(len(data)), mtime: sysFileModTime}, nil
	}
	if a.isMem(abs) {
		return a.mem.Lstat(ctx, abs)
	}
	// Native backends can expose real Lstat; logical UFS backends fall back to Stat.
	if err := a.gateMeta(abs); err != nil {
		return nil, err
	}
	if native, ok := a.backing.(interface {
		Lstat(string) (stdfs.FileInfo, error)
	}); ok {
		return native.Lstat(abs)
	}
	return a.backing.Stat(abs)
}

func (a *ufsAdapter) ReadDir(ctx context.Context, name string) ([]stdfs.DirEntry, error) {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, true)
	if a.isMem(abs) {
		return a.mem.ReadDir(ctx, abs)
	}
	if err := a.gate(abs, vbox.OpRead, false); err != nil {
		return nil, err
	}
	if native, ok := a.backing.(interface {
		ReadDirChecked(string, func(string, vbox.FileOp) error) ([]stdfs.DirEntry, error)
	}); ok {
		return native.ReadDirChecked(abs, a.gateResolved)
	}
	return a.backing.ReadDir(abs)
}

func (a *ufsAdapter) Readlink(ctx context.Context, name string) (string, error) {
	abs := a.resolve(name)
	if a.isMem(abs) {
		return a.mem.Readlink(ctx, abs)
	}
	return "", &stdfs.PathError{Op: "readlink", Path: abs, Err: ErrUnsupportedOp}
}

func (a *ufsAdapter) Realpath(ctx context.Context, name string) (string, error) {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, true)
	if _, ok := a.sysFileData(abs); ok {
		return abs, nil
	}
	if a.isMem(abs) {
		return a.mem.Realpath(ctx, abs)
	}
	// UFS 无符号链接：realpath = 词法归一。
	if err := a.gateMeta(abs); err != nil {
		return "", err
	}
	return abs, nil
}

func (a *ufsAdapter) Symlink(ctx context.Context, target, linkName string) error {
	abs := a.resolve(linkName)
	abs = a.resolveMemSymlinks(ctx, abs, false)
	if a.isMem(abs) {
		return a.mem.Symlink(ctx, target, abs)
	}
	return &stdfs.PathError{Op: "symlink", Path: abs, Err: ErrUnsupportedOp}
}

func (a *ufsAdapter) Link(ctx context.Context, oldName, newName string) error {
	abs := a.resolve(newName)
	abs = a.resolveMemSymlinks(ctx, abs, false)
	if a.isMem(abs) {
		return a.mem.Link(ctx, a.resolve(oldName), abs)
	}
	return &stdfs.PathError{Op: "link", Path: abs, Err: ErrUnsupportedOp}
}

func (a *ufsAdapter) Chmod(ctx context.Context, name string, mode stdfs.FileMode) error {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, true)
	if a.isMem(abs) {
		return a.mem.Chmod(ctx, abs, mode)
	}
	if err := a.gate(abs, vbox.OpWrite, false); err != nil {
		return err
	}
	// backing 支持则委派（host OS 可持久化执行位——脚本 chmod +x 生效）；
	// cloud UFS 无权限位模型——chmod 语义上即 noop（不是错误：mkdir/cp 内建
	// 的收尾 Chmod 不应因此假失败）。可执行位不持久化（验收 8：Stat 不带 x
	// 位 → ./x.sh 不可执行，工具描述引导 bash x.sh）。
	if cb, ok := a.backing.(interface {
		Chmod(name string, mode stdfs.FileMode) error
	}); ok {
		return cb.Chmod(abs, mode)
	}
	return nil
}

func (a *ufsAdapter) Chown(ctx context.Context, name string, uid, gid uint32, follow bool) error {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, follow)
	if a.isMem(abs) {
		return a.mem.Chown(ctx, abs, uid, gid, follow)
	}
	return &stdfs.PathError{Op: "chown", Path: abs, Err: ErrUnsupportedOp}
}

func (a *ufsAdapter) Chtimes(ctx context.Context, name string, atime, mtime time.Time) error {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, true)
	if a.isMem(abs) {
		return a.mem.Chtimes(ctx, abs, atime, mtime)
	}
	if err := a.gate(abs, vbox.OpWrite, false); err != nil {
		return err
	}
	// vfs.FS 无 Chtimes：mtime 语义降级为 no-op（touch/cp -p/tar 不因此失败；
	// 记录在案。backing 均无此方法，曾有的能力探测分支已随评审移除）。
	return nil
}

func (a *ufsAdapter) Lchtimes(ctx context.Context, name string, atime, mtime time.Time) error {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, false)
	if a.isMem(abs) {
		return a.mem.Lchtimes(ctx, abs, atime, mtime)
	}
	return a.Chtimes(ctx, abs, atime, mtime)
}

func (a *ufsAdapter) MkdirAll(ctx context.Context, name string, perm stdfs.FileMode) error {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, true)
	if a.isMem(abs) {
		return a.mem.MkdirAll(ctx, abs, perm)
	}
	// 幂等短路（对齐 os.MkdirAll 语义）：jail 内已存在的目录直接返回 nil——
	// 引擎 init 会 MkdirAll(workingDir)，根/会话目录多已存在，不该被写门拦下。
	// 短路同样受 jail 约束，避免界外目录存在性被未过门预 Stat 探测。
	if a.inJail(abs) {
		if fi, err := a.backing.Stat(abs); err == nil && fi.IsDir() {
			return nil
		}
	}
	if err := a.gate(abs, vbox.OpWrite, false); err != nil {
		return err
	}
	if native, ok := a.backing.(interface {
		MkdirAllChecked(string, stdfs.FileMode, func(string, vbox.FileOp) error) error
	}); ok {
		return native.MkdirAllChecked(abs, perm, a.gateResolved)
	}
	return a.backing.MkdirAll(abs, perm)
}

func (a *ufsAdapter) Mkfifo(ctx context.Context, name string, perm stdfs.FileMode) error {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, false)
	if a.isMem(abs) {
		return a.mem.Mkfifo(ctx, abs, perm)
	}
	return &stdfs.PathError{Op: "mkfifo", Path: abs, Err: ErrUnsupportedOp}
}

func (a *ufsAdapter) Remove(ctx context.Context, name string, recursive bool) error {
	abs := a.resolve(name)
	abs = a.resolveMemSymlinks(ctx, abs, false)
	if a.isMem(abs) {
		return a.mem.Remove(ctx, abs, recursive)
	}
	// unlink 语义：删的是路径本身（NoFollow，2026-09-22 .venv 修复同口径）。
	if err := a.gate(abs, vbox.OpWrite, true); err != nil {
		return err
	}
	if !recursive {
		if native, ok := a.backing.(interface {
			RemoveChecked(string, func(string, vbox.FileOp) error) error
		}); ok {
			return native.RemoveChecked(abs, a.gateResolved)
		}
	}
	if !recursive {
		// rmdir 语义：非空目录不删（RemoveAll 无此区分，在此补齐）。
		if fi, err := a.backing.Stat(abs); err == nil && fi.IsDir() {
			if entries, rerr := a.backing.ReadDir(abs); rerr == nil && len(entries) > 0 {
				return &stdfs.PathError{Op: "remove", Path: abs, Err: errors.New("directory not empty")}
			}
		}
	}
	return a.backing.RemoveAll(abs)
}

func (a *ufsAdapter) Rename(ctx context.Context, oldName, newName string) error {
	oldAbs := a.resolveMemSymlinks(ctx, a.resolve(oldName), false)
	newAbs := a.resolveMemSymlinks(ctx, a.resolve(newName), false)
	oldMem, newMem := a.isMem(oldAbs), a.isMem(newAbs)
	if oldMem && newMem {
		return a.mem.Rename(ctx, oldAbs, newAbs)
	}
	if oldMem != newMem {
		// 跨层 rename 不支持（内存层 per-session 即弃；引擎 cp 走读写复制）。
		return &stdfs.PathError{Op: "rename", Path: oldAbs + " -> " + newAbs, Err: errors.New("cross-layer rename unsupported")}
	}
	// rename 两端都判写（NoFollow——作用于路径本身）。
	if err := a.gate(oldAbs, vbox.OpWrite, true); err != nil {
		return err
	}
	if err := a.gate(newAbs, vbox.OpWrite, true); err != nil {
		return err
	}
	if native, ok := a.backing.(interface {
		RenameChecked(string, string, func(string, vbox.FileOp) error) error
	}); ok {
		return native.RenameChecked(oldAbs, newAbs, a.gateResolved)
	}
	return a.backing.Rename(oldAbs, newAbs)
}

type checkedOpener interface {
	OpenChecked(string, int, stdfs.FileMode, func(string, vbox.FileOp) error) (*os.File, error)
}

func (a *ufsAdapter) Getwd() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cwd
}

func (a *ufsAdapter) Chdir(name string) error {
	abs := a.resolve(name)
	ctx := context.Background()
	abs = a.resolveMemSymlinks(ctx, abs, true)
	var fi stdfs.FileInfo
	var err error
	if a.isMem(abs) {
		fi, err = a.mem.Stat(ctx, abs)
	} else {
		if gerr := a.gateMeta(abs); gerr != nil {
			return gerr
		}
		fi, err = a.backing.Stat(abs)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return &stdfs.PathError{Op: "chdir", Path: abs, Err: errors.New("not a directory")}
	}
	a.mu.Lock()
	a.cwd = abs
	a.mu.Unlock()
	return nil
}

// --- gbfs.File 适配 ---

// roFile 包装只读 vfs.File 为 gbfs.File（Write 拒绝）。
type roFile struct {
	stdfs.File
	name string
}

func (f roFile) Write([]byte) (int, error) {
	return 0, &stdfs.PathError{Op: "write", Path: f.name, Err: stdfs.ErrPermission}
}

// stagedFile 把 vfs 暂存写句柄适配为 gbfs.File：写失败后的 Close 不得发布
// 半截内容（改为 Abort 并把写错误回传给调用方）；发布失败同样 Abort 释放暂存。
type stagedFile struct {
	vfs.StagedFile
	name   string
	failed error
}

func (f *stagedFile) Write(p []byte) (int, error) {
	n, err := f.StagedFile.Write(p)
	if err != nil {
		f.failed = err
	}
	return n, err
}

func (f *stagedFile) Close() error {
	if f.failed != nil {
		_ = f.StagedFile.Abort()
		return &stdfs.PathError{Op: "write", Path: f.name, Err: f.failed}
	}
	if err := f.StagedFile.Close(); err != nil {
		_ = f.StagedFile.Abort()
		return err
	}
	return nil
}

// sysFile 是合成只读系统文件句柄（内容来自平台，不落任何 backing）：读成功、
// 写永远 EPERM（写意图的 OpenFile 根本不路由到这里，会落到 gate 硬拒）。
type sysFile struct {
	name   string
	data   []byte
	off    int64
	closed bool
}

func newSysFile(name string, data []byte) *sysFile {
	return &sysFile{name: name, data: append([]byte(nil), data...)}
}

func (f *sysFile) Read(p []byte) (int, error) {
	if f.closed {
		return 0, &stdfs.PathError{Op: "read", Path: f.name, Err: stdfs.ErrClosed}
	}
	if f.off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.off:])
	f.off += int64(n)
	return n, nil
}

func (f *sysFile) Write([]byte) (int, error) {
	return 0, &stdfs.PathError{Op: "write", Path: f.name, Err: stdfs.ErrPermission}
}

func (f *sysFile) Seek(offset int64, whence int) (int64, error) {
	if f.closed {
		return 0, &stdfs.PathError{Op: "seek", Path: f.name, Err: stdfs.ErrClosed}
	}
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = f.off + offset
	case io.SeekEnd:
		next = int64(len(f.data)) + offset
	default:
		return 0, &stdfs.PathError{Op: "seek", Path: f.name, Err: stdfs.ErrInvalid}
	}
	if next < 0 {
		return 0, &stdfs.PathError{Op: "seek", Path: f.name, Err: stdfs.ErrInvalid}
	}
	f.off = next
	return next, nil
}

func (f *sysFile) Close() error {
	f.closed = true
	return nil
}

func (f *sysFile) Stat() (stdfs.FileInfo, error) {
	return synthFileInfo{name: f.name, size: int64(len(f.data)), mtime: sysFileModTime}, nil
}

// sysFileModTime 合成系统文件的固定 mtime（内容随平台发布变化，不用 now——
// 每次 exec 同一文件 mtime 稳定，ls -l 不乱跳）。
var sysFileModTime = time.Unix(1700000000, 0)

// synthFileInfo 合成文件的最小 FileInfo（只读系统文件与未落盘的缓冲文件共用
// 一个实现）：mtime 由调用方给——系统文件用固定值（见 sysFileModTime），未
// 落盘的缓冲文件用 now（尚无稳定 mtime）。
type synthFileInfo struct {
	name  string
	size  int64
	mtime time.Time
}

func (s synthFileInfo) Name() string {
	if idx := strings.LastIndex(s.name, "/"); idx >= 0 {
		return s.name[idx+1:]
	}
	return s.name
}
func (s synthFileInfo) Size() int64          { return s.size }
func (s synthFileInfo) Mode() stdfs.FileMode { return 0o644 }
func (s synthFileInfo) ModTime() time.Time   { return s.mtime }
func (s synthFileInfo) IsDir() bool          { return false }
func (s synthFileInfo) Sys() any             { return nil }

// 接口断言：合成文件实现引擎 FS 文件契约。
var _ gbfs.File = (*sysFile)(nil)

// bufferedWriteFile 读改写回退文件：装载现有内容到内存缓冲，Write 按光标
// 覆盖/追加，Close 时整写回 backing。
type bufferedWriteFile struct {
	ctx     context.Context
	backing vfs.FS
	name    string
	buf     []byte
	off     int64
	closed  bool
}

func newBufferedWriteFile(ctx context.Context, backing vfs.FS, name string, appendMode bool) (gbfs.File, error) {
	f := &bufferedWriteFile{ctx: ctx, backing: backing, name: name}
	data, err := backing.ReadFileContext(ctx, name)
	if err != nil {
		if !errors.Is(err, stdfs.ErrNotExist) {
			return nil, err
		}
		data = nil
	}
	f.buf = append([]byte(nil), data...)
	if appendMode {
		f.off = int64(len(f.buf))
	}
	return f, nil
}

func (f *bufferedWriteFile) Read(p []byte) (int, error) {
	if f.off >= int64(len(f.buf)) {
		return 0, io.EOF
	}
	n := copy(p, f.buf[f.off:])
	f.off += int64(n)
	return n, nil
}

func (f *bufferedWriteFile) Write(p []byte) (int, error) {
	if f.closed {
		return 0, &stdfs.PathError{Op: "write", Path: f.name, Err: stdfs.ErrClosed}
	}
	end := f.off + int64(len(p))
	if end > int64(len(f.buf)) {
		grown := make([]byte, end)
		copy(grown, f.buf)
		f.buf = grown
	}
	copy(f.buf[f.off:], p)
	f.off = end
	return len(p), nil
}

func (f *bufferedWriteFile) Close() error {
	if f.closed {
		return nil
	}
	f.closed = true
	return f.backing.WriteFileContext(f.ctx, f.name, f.buf, 0o644)
}

func (f *bufferedWriteFile) Stat() (stdfs.FileInfo, error) {
	if fi, err := f.backing.Stat(f.name); err == nil {
		return fi, nil
	}
	// 新文件尚未落盘：合成最小 FileInfo。
	return synthFileInfo{name: f.name, size: int64(len(f.buf)), mtime: time.Now()}, nil
}

// 接口断言：适配器实现引擎 FS 契约。
var _ gbfs.FileSystem = (*ufsAdapter)(nil)
