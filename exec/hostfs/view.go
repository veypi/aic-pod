package hostfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
	"github.com/veypi/vfs"
)

// View adapts text editing/search to the same FS implementation used by RTC.
// AI write/edit 使用无条件覆盖；内容哈希只由前端结构化保存通道传入。
func (f *FS) View(ctx context.Context, c protocol.Caller) vfs.FS {
	return &fileView{f: f, ctx: ctx, call: Call{Caller: c, Owner: Owner(c), Command: "fs"}}
}

type fileView struct {
	f    *FS
	ctx  context.Context
	call Call
}

func (v *fileView) location(name string) (protocol.FSPath, error) {
	if runtime.GOOS == "windows" {
		// 规范形 → OS 原生路径（/tmp 虚拟别名 cygwin 式映射 os.TempDir()，
		// 与 Decide 侧 vbox.HostPathToOS 同口径；映射本体在 protocol.HostPathToOS）。
		q, err := protocol.HostPathToOS(name, os.TempDir())
		if err != nil {
			return protocol.FSPath{}, protocol.FSFail("invalid_argument", "Windows file operations require a drive path (/c/…)")
		}
		name = q
	}
	abs, err := filepath.Abs(filepath.FromSlash(name))
	if err != nil {
		return protocol.FSPath{}, err
	}
	for _, r := range v.f.roots {
		rel, err := relWithin(r, abs)
		if err != nil {
			continue
		}
		segments := []string{}
		if rel != "." {
			segments = strings.Split(rel, string(filepath.Separator))
		}
		p := protocol.FSPath{RootID: r.ID, Segments: segments}
		return p, p.Validate(runtime.GOOS == "windows")
	}
	return protocol.FSPath{}, protocol.FSFail("permission_denied", "Path is outside filesystem roots")
}

// call 返回以 method 标记的调用上下文（类型化入口与 JSON 分发共用同一
// 具体方法与校验授权链——批次 2 解除「编码 JSON → 重新解析」的内部回环）。
func (v *fileView) callAs(method string) Call {
	call := v.call
	call.Method = method
	return call
}

// echoPath 把底层错误里的路径改写为调用者传入的形态（fileView 各方法用
// `defer func() { err = echoPath(name, err) }()` 统一回显）：pod 侧 os.Root 系调用
// 只报根内相对名（"statat fsedit-nope: no such file or directory"），调用者（平台 fs
// 工具）拿到这种路径无法纠偏。非 *fs.PathError（规则表拒绝、协议 Fault、context
// 取消等）原样透出。
func echoPath(name string, err error) error {
	if err == nil {
		return nil
	}
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		return err
	}
	return &fs.PathError{Op: pe.Op, Path: name, Err: pe.Err}
}

// withContext 返回绑定 ctx 的视图副本（请求级 ctx 贯穿权限复核与读写）。
func (v *fileView) withContext(ctx context.Context) *fileView {
	if ctx == nil || ctx == v.ctx {
		return v
	}
	scoped := *v
	scoped.ctx = ctx
	return &scoped
}

func (v *fileView) Stat(name string) (result fs.FileInfo, err error) {
	defer func() { err = echoPath(name, err) }()
	if runtime.GOOS == "windows" && name == "/" {
		return virtualDir("/"), v.ctx.Err()
	}
	p, err := v.location(name)
	if err != nil {
		return nil, err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	return v.f.info(v.ctx, v.call, p, false)
}
func (v *fileView) Open(name string) (result vfs.File, err error) {
	defer func() { err = echoPath(name, err) }()
	p, err := v.location(name)
	if err != nil {
		return nil, err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	r, abs, err := v.f.check(v.ctx, v.call, p, false)
	if err != nil {
		return nil, err
	}
	h, base, err := parent(r, abs)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	info, err := h.Lstat(base)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, protocol.FSFail("unsupported", "Text reads require a regular file")
	}
	file, err := openRegular(h, base)
	if err != nil {
		return nil, err
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(actual, info) || fileStamp(actual) != fileStamp(info) {
		file.Close()
		return nil, protocol.FSFail("source_changed", "File changed during open")
	}
	return &viewReadFile{checkedFile: &checkedFile{File: file, check: func() error {
		if err := v.ctx.Err(); err != nil {
			return err
		}
		if err := v.f.cfg.Check(v.ctx, v.call, abs, false); err != nil {
			return err
		}
		current, err := file.Stat()
		if err != nil {
			return err
		}
		if fileStamp(current) != fileStamp(info) {
			return protocol.FSFail("source_changed", "File changed while reading")
		}
		return nil
	}}, name: name}, nil
}

// OpenContext 打开绑定 ctx 的只读句柄（权限复核与读都跟随 ctx）。
func (v *fileView) OpenContext(ctx context.Context, name string) (vfs.File, error) {
	if ctx == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: vfs.ErrInvalid}
	}
	return v.withContext(ctx).Open(name)
}

type checkedFile struct {
	*os.File
	check func() error
}

func (f *checkedFile) Read(p []byte) (int, error) {
	if err := f.check(); err != nil {
		return 0, err
	}
	n, err := f.File.Read(p)
	if verify := f.check(); verify != nil {
		return 0, verify
	}
	return n, err
}

// viewReadFile 把带权限复核的只读句柄适配为 vfs.File：ReadAt 同样逐次复核，
// 写方法一律 ErrReadOnly。
type viewReadFile struct {
	*checkedFile
	name string
}

func (f *viewReadFile) ReadAt(p []byte, off int64) (int, error) {
	if err := f.check(); err != nil {
		return 0, err
	}
	n, err := f.File.ReadAt(p, off)
	if verify := f.check(); verify != nil {
		return 0, verify
	}
	return n, err
}

func (f *viewReadFile) Write([]byte) (int, error) {
	return 0, &fs.PathError{Op: "write", Path: f.name, Err: vfs.ErrReadOnly}
}

func (f *viewReadFile) WriteAt([]byte, int64) (int, error) {
	return 0, &fs.PathError{Op: "write", Path: f.name, Err: vfs.ErrReadOnly}
}

func (f *viewReadFile) Sync() error { return nil }
func (v *fileView) ReadFile(name string) ([]byte, error) {
	f, err := v.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 64<<20+1))
	if len(data) > 64<<20 {
		return nil, protocol.FSFail("output_limit", "Text file exceeds 64 MiB")
	}
	return data, err
}

// ReadFileContext 整读并跟随 ctx。
func (v *fileView) ReadFileContext(ctx context.Context, name string) ([]byte, error) {
	if ctx == nil {
		return nil, &fs.PathError{Op: "read", Path: name, Err: vfs.ErrInvalid}
	}
	return v.withContext(ctx).ReadFile(name)
}
func (v *fileView) ReadDir(name string) (result []fs.DirEntry, err error) {
	defer func() { err = echoPath(name, err) }()
	if runtime.GOOS == "windows" && name == "/" {
		if err := v.ctx.Err(); err != nil {
			return nil, err
		}
		v.f.mu.Lock()
		defer v.f.mu.Unlock()
		out := []fs.DirEntry{}
		for _, root := range v.f.roots {
			if _, _, err := v.f.check(v.ctx, v.call, protocol.FSPath{RootID: root.ID}, false); err == nil {
				// 条目名为规范形首段（"c"——子路径拼接得 /c 规范形）。
				out = append(out, virtualDir(strings.ToLower(strings.TrimSuffix(filepath.VolumeName(root.Path), ":"))))
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
		return out, nil
	}
	p, err := v.location(name)
	if err != nil {
		return nil, err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	dir, _, err := v.f.directory(v.ctx, v.call, p, false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	file, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	entries, err := file.ReadDir(v.f.cfg.MaxDirectoryEntries + 1)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(entries) > v.f.cfg.MaxDirectoryEntries {
		return nil, protocol.FSFail("overloaded", "Directory limit")
	}
	out := []fs.DirEntry{}
	for _, entry := range entries {
		if _, _, err := v.f.check(v.ctx, v.call, child(p, entry.Name()), false); err == nil {
			out = append(out, entry)
		}
	}
	return out, nil
}
func (v *fileView) commit(name string, r io.Reader, size int64, condition protocol.FSCondition) error {
	p, err := v.location(name)
	if err != nil {
		return err
	}
	source, err := v.f.cfg.Bytes.UploadFor(v.ctx, v.call.Owner, v.call.creator(), r, &size, "", "")
	if err != nil {
		return err
	}
	defer v.f.cfg.Bytes.Release(v.call.Owner, source.Ref)
	_, err = v.f.executeParsed(v.ctx, v.callAs("write"), writeArgs{Path: p, Source: source.Ref, Condition: condition})
	return err
}
func (v *fileView) WriteFile(name string, data []byte, perm fs.FileMode) (err error) {
	defer func() { err = echoPath(name, err) }()
	return v.commit(name, bytes.NewReader(data), int64(len(data)), protocol.FSCondition{Any: true})
}

// WriteFileContext 整写并跟随 ctx。
func (v *fileView) WriteFileContext(ctx context.Context, name string, data []byte, perm fs.FileMode) error {
	if ctx == nil {
		return &fs.PathError{Op: "write", Path: name, Err: vfs.ErrInvalid}
	}
	return v.withContext(ctx).WriteFile(name, data, perm)
}

// WriteFileIfHash 目标当前内容哈希必须匹配才整写（host 侧原子校验）。
func (v *fileView) WriteFileIfHash(name, expectedHash string, data []byte, perm fs.FileMode) (err error) {
	defer func() { err = echoPath(name, err) }()
	return v.commit(name, bytes.NewReader(data), int64(len(data)), protocol.FSCondition{Hash: expectedHash})
}

// CreateContext 打开暂存写句柄：内容先写入临时文件，Close 成功才经 host 提交
// （条件由 WriteOptions 决定：Exclusive → 目标必须不存在，ExpectedHash → 当前
// 内容哈希必须匹配）；Abort 丢弃暂存内容。
func (v *fileView) CreateContext(ctx context.Context, name string, options vfs.WriteOptions) (result vfs.StagedFile, err error) {
	defer func() { err = echoPath(name, err) }()
	if ctx == nil {
		return nil, &fs.PathError{Op: "create", Path: name, Err: vfs.ErrInvalid}
	}
	if options.Exclusive && options.ExpectedHash != "" {
		return nil, &fs.PathError{Op: "create", Path: name, Err: vfs.ErrInvalid}
	}
	condition := protocol.FSCondition{Any: true}
	switch {
	case options.Exclusive:
		condition = protocol.FSCondition{Absent: true}
	case options.ExpectedHash != "":
		condition = protocol.FSCondition{Hash: options.ExpectedHash}
	}
	file, err := os.CreateTemp(v.f.cfg.Bytes.dir, "text-")
	if err != nil {
		return nil, err
	}
	scoped := v.withContext(ctx)
	return &commitFile{File: file, commit: func() error {
		info, err := file.Stat()
		if err != nil {
			return err
		}
		return scoped.commit(name, io.NewSectionReader(file, 0, info.Size()), info.Size(), condition)
	}}, nil
}

type commitFile struct {
	*os.File
	commit func() error
	closed bool
}

func (f *commitFile) Write(p []byte) (int, error) {
	pos, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if pos+int64(len(p)) > 64<<20 {
		return 0, protocol.FSFail("output_limit", "Text output exceeds 64 MiB")
	}
	return f.File.Write(p)
}

func (f *commitFile) Close() error {
	if f.closed {
		return nil
	}
	f.closed = true
	err := f.commit()
	f.File.Close()
	os.Remove(f.Name())
	return err
}

// Abort 丢弃暂存内容，不提交。
func (f *commitFile) Abort() error {
	if f.closed {
		return nil
	}
	f.closed = true
	err := f.File.Close()
	if removeErr := os.Remove(f.Name()); err == nil && !errors.Is(removeErr, fs.ErrNotExist) {
		err = removeErr
	}
	return err
}
func (v *fileView) MkdirAll(name string, perm fs.FileMode) (err error) {
	defer func() { err = echoPath(name, err) }()
	p, err := v.location(name)
	if err != nil {
		return err
	}
	if len(p.Segments) == 0 {
		return nil
	}
	_, err = v.f.executeParsed(v.ctx, v.callAs("mkdir"), mkdirArgs{Path: p, Parents: true, ExistOK: true})
	return err
}

// Remove 删除单个文件或空目录（不递归；不存在即报错）。
func (v *fileView) Remove(name string) (err error) {
	defer func() { err = echoPath(name, err) }()
	p, err := v.location(name)
	if err != nil {
		return err
	}
	_, err = v.f.executeParsed(v.ctx, v.callAs("remove"), removeArgs{Path: p, Recursive: false, MissingOK: false})
	return err
}
func (v *fileView) RemoveAll(name string) (err error) {
	defer func() { err = echoPath(name, err) }()
	p, err := v.location(name)
	if err != nil {
		return err
	}
	_, err = v.f.executeParsed(v.ctx, v.callAs("remove"), removeArgs{Path: p, Recursive: true, MissingOK: true})
	return err
}
func (v *fileView) Rename(from, to string) (err error) {
	// 报错回显源路径（move 类失败以 src 侧为主）。
	defer func() { err = echoPath(from, err) }()
	src, err := v.location(from)
	if err != nil {
		return err
	}
	dst, err := v.location(to)
	if err != nil {
		return err
	}
	_, err = v.f.executeParsed(v.ctx, v.callAs("move"), moveArgs{Src: src, Dst: dst, Condition: protocol.FSCondition{Any: true}})
	return err
}

// CollectGarbage 没有独立内容垃圾可回收。
func (v *fileView) CollectGarbage(ctx context.Context, olderThan time.Duration) (int, error) {
	if ctx == nil || olderThan < 0 {
		return 0, vfs.ErrInvalid
	}
	return 0, nil
}

// Close 不持有需要释放的资源（视图按请求创建，句柄各自关闭）。
func (v *fileView) Close() error { return nil }

// Synthetic drive listing is FS domain data, with no mutable resource handle.
type virtualDir string

func (v virtualDir) Name() string               { return string(v) }
func (v virtualDir) Size() int64                { return 0 }
func (v virtualDir) Mode() fs.FileMode          { return fs.ModeDir | 0555 }
func (v virtualDir) ModTime() time.Time         { return time.Unix(0, 0) }
func (v virtualDir) IsDir() bool                { return true }
func (v virtualDir) Sys() any                   { return nil }
func (v virtualDir) Type() fs.FileMode          { return fs.ModeDir }
func (v virtualDir) Info() (fs.FileInfo, error) { return v, nil }
