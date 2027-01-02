package execution

import (
	"context"
	stdfs "io/fs"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	gbfs "github.com/veypi/vsh/fs"
)

// DefaultMemMaxBytes 是 UFS 内存层（MemPrefixes，cloud = /dev /proc）单次执行
// 的默认总字节上限（256 MiB）。vsh Limits.MaxFileBytes 只约束命令读物化，
// 不是存储配额——没有这层上限时单次脚本可往内存层写任意多个大文件把宿主
// 进程打到 OOM。
const DefaultMemMaxBytes int64 = 256 << 20

// memLayerFS 是 ufsAdapter 对内存层使用的完整接口（含基础接口之外的
// Mkfifo / Lchtimes，与 MemoryFS 的具体方法对齐）。
type memLayerFS interface {
	gbfs.FileSystem
	Mkfifo(ctx context.Context, name string, perm stdfs.FileMode) error
	Lchtimes(ctx context.Context, name string, atime, mtime time.Time) error
}

// memQuotaFS 包装内存层 FileSystem，对常规文件当前占用总字节数记账，写入
// 超过 limit 时在落内存前直接拒绝（ENOSPC），不分配超额内存。
//
// 记账模型：按目录项（逻辑绝对路径）计费，sizes 只保存当前仍存在且为常规文件
// 的真实 Stat 大小（硬链按目录项各计一份，保守不超记删除释放），used 恒等于
// sum(sizes)。所有影响大小/键空间的修改与句柄写入都在 q.mu 下串行执行，并以
// 底层真实 Stat 大小结算 after-before 增量——句柄私有 offset 只用于写前粗估，
// 绝不作为记账依据。锁序恒为 q.mu → 底层 MemoryFS 锁，绝不反向。
type memQuotaFS struct {
	memLayerFS
	mu    sync.Mutex
	limit int64
	used  int64
	sizes map[string]int64
}

func newMemQuotaFS(base memLayerFS, limit int64) *memQuotaFS {
	if limit <= 0 {
		limit = DefaultMemMaxBytes
	}
	return &memQuotaFS{
		memLayerFS: base,
		limit:      limit,
		sizes:      make(map[string]int64),
	}
}

// syncKeyLocked 用底层当前真实 Stat 刷新单个路径的记账（不存在或非普通文件则移除）。
func (q *memQuotaFS) syncKeyLocked(ctx context.Context, abs string) int64 {
	fi, err := q.memLayerFS.Stat(ctx, abs)
	if err != nil || !fi.Mode().IsRegular() {
		delete(q.sizes, abs)
		return 0
	}
	q.sizes[abs] = fi.Size()
	return fi.Size()
}

func (q *memQuotaFS) recalcUsedLocked() {
	sum := int64(0)
	for _, sz := range q.sizes {
		sum += sz
	}
	q.used = sum
}

// reconcileLocked 清理已不存在/非普通文件的记账键并刷新现存键大小，重算 used。
func (q *memQuotaFS) reconcileLocked(ctx context.Context) {
	for key := range q.sizes {
		q.syncKeyLocked(ctx, key)
	}
	q.recalcUsedLocked()
}

func (q *memQuotaFS) OpenFile(ctx context.Context, name string, flag int, perm stdfs.FileMode) (gbfs.File, error) {
	writeIntent := flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0
	if !writeIntent {
		return q.memLayerFS.OpenFile(ctx, name, flag, perm)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	abs := gbfs.Resolve(q.Getwd(), name)
	file, err := q.memLayerFS.OpenFile(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	// O_TRUNC（含非写模式 flag 下底层忽略 O_TRUNC 的情况）与 O_CREATE 之后
	// 一律以真实 Stat 入账，不凭 flag 猜测文件大小。
	size := q.syncKeyLocked(ctx, abs)
	q.recalcUsedLocked()
	offset := int64(0)
	if flag&os.O_APPEND != 0 {
		offset = size
	}
	return &memQuotaFile{File: file, owner: q, path: abs, flag: flag, offset: offset}, nil
}

func (q *memQuotaFS) Remove(ctx context.Context, name string, recursive bool) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	abs := gbfs.Resolve(q.Getwd(), name)
	if err := q.memLayerFS.Remove(ctx, name, recursive); err != nil {
		return err
	}
	delete(q.sizes, abs)
	if recursive {
		for key := range q.sizes {
			if strings.HasPrefix(key, abs+"/") {
				delete(q.sizes, key)
			}
		}
	}
	q.reconcileLocked(ctx)
	return nil
}

func (q *memQuotaFS) Rename(ctx context.Context, oldName, newName string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	oldAbs := gbfs.Resolve(q.Getwd(), oldName)
	newAbs := gbfs.Resolve(q.Getwd(), newName)
	if err := q.memLayerFS.Rename(ctx, oldName, newName); err != nil {
		return err
	}
	if oldAbs != newAbs {
		moved := make(map[string]int64)
		for key, sz := range q.sizes {
			if key == oldAbs || strings.HasPrefix(key, oldAbs+"/") {
				moved[newAbs+strings.TrimPrefix(key, oldAbs)] = sz
				delete(q.sizes, key)
			}
		}
		for key, sz := range moved {
			q.sizes[key] = sz
		}
	}
	q.reconcileLocked(ctx)
	return nil
}

func (q *memQuotaFS) Link(ctx context.Context, oldName, newName string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	newAbs := gbfs.Resolve(q.Getwd(), newName)
	if err := q.memLayerFS.Link(ctx, oldName, newName); err != nil {
		return err
	}
	// 按目录项计费：Link 新增一条记录，Remove 只释放被删路径那一条，不误扣其它硬链。
	q.syncKeyLocked(ctx, newAbs)
	q.recalcUsedLocked()
	return nil
}

type memQuotaFile struct {
	gbfs.File
	owner *memQuotaFS
	path  string
	flag  int
	// offset 是句柄私有写位置的近似值（仅用于写前 ENOSPC 预检），
	// 真实计费完全由 owner.mu 保护下的前后 Stat 大小差结算。
	offset int64
}

func (f *memQuotaFile) Write(p []byte) (int, error) {
	f.owner.mu.Lock()
	defer f.owner.mu.Unlock()
	ctx := context.Background()
	before := int64(0)
	if fi, err := f.owner.memLayerFS.Stat(ctx, f.path); err == nil && fi.Mode().IsRegular() {
		before = fi.Size()
	}
	baseOffset := f.offset
	if f.flag&os.O_APPEND != 0 {
		baseOffset = before
	}
	estEnd := baseOffset + int64(len(p))
	if estEnd < before {
		estEnd = before
	}
	if estDelta := estEnd - before; estDelta > 0 && f.owner.used+estDelta > f.owner.limit {
		return 0, &stdfs.PathError{Op: "write", Path: f.path, Err: syscall.ENOSPC}
	}

	n, err := f.File.Write(p)
	// 无论写成功还是部分写后报错，都按底层真实 Stat 结算实际 delta。
	after := before
	if fi, serr := f.owner.memLayerFS.Stat(ctx, f.path); serr == nil && fi.Mode().IsRegular() {
		after = fi.Size()
		f.owner.sizes[f.path] = after
	} else {
		delete(f.owner.sizes, f.path)
	}
	f.owner.recalcUsedLocked()
	if f.flag&os.O_APPEND != 0 {
		f.offset = after
	} else {
		f.offset = baseOffset + int64(n)
	}
	return n, err
}

func (f *memQuotaFile) Read(p []byte) (int, error) {
	f.owner.mu.Lock()
	defer f.owner.mu.Unlock()
	n, err := f.File.Read(p)
	f.offset += int64(n)
	return n, err
}
