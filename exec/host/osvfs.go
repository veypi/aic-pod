package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
	"github.com/veypi/vfs"
)

// OSVFS 是 OS 本地文件系统的 vfs.FS 实现（物理 host 执行环境）。
//
// 路径模型（2026-09-24 全局统一 /c/ 类 Linux 规范形，废除 C:/ 盘符形）：
//   - 输入为公共规范形：斜杠分隔绝对路径；Windows 盘符 = 首段单字母
//     （/c/…，/c = 盘符根）。C:/…、C:\… 等输入形由 protocol.NormalizeHostPath
//     容错归一；
//   - Windows 下 "/" 是虚拟挂载根：ReadDir 返回盘符挂载列表（c、d…），
//     Stat 返回合成目录信息；其余操作作用于 "/" 报错；
//   - Windows 下 /tmp 是虚拟别名（cygwin 式语义）：映射到 os.TempDir()，
//     与规则表侧 canonical（vbox.HostPathToOS）同口径——vsh 引擎布局
//     初始化与脚本的 /tmp 写在 win 上有真实落点；
//   - Windows 下非盘符绝对路径（/x）一律拒绝——虚拟根下只有盘符挂载。
type OSVFS struct{}

var _ vfs.FS = OSVFS{}

// errVirtualRoot 是 "/" 虚拟挂载根上执行非列举类操作的统一错误。
var errVirtualRoot = errors.New(`fs: "/" is a virtual drive-list root on this host (ls it to enumerate drives; file operations require a drive path like /c/…)`)

// isVirtualRoot 报告 name 是否为 windows 虚拟挂载根。
func isVirtualRoot(name string) bool { return runtime.GOOS == "windows" && name == "/" }

// toOS 把规范形路径映射为 OS 路径（非 Windows 为恒等映射；Windows 见 winToOS）。
func toOS(p string) (string, error) {
	if runtime.GOOS == "windows" {
		return winToOS(p)
	}
	return p, nil
}

// winToOS 把规范形路径映射为 Windows OS 路径（纯函数，跨平台可测）：
// 映射本体在 protocol.HostPathToOS（归一 → /tmp 别名 → 盘符），本层只保留
// 错误口径：
//   - "/" → errVirtualRoot（Stat/ReadDir 特判，其余操作拒绝）；
//   - 其余 /…（非盘符绝对路径）→ 错误：虚拟根下只有盘符挂载。
func winToOS(p string) (string, error) {
	p = protocol.NormalizeHostPath(p)
	if p == "/" {
		return "", errVirtualRoot
	}
	if q, err := protocol.HostPathToOS(p, os.TempDir()); err == nil {
		return q, nil
	}
	if strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("fs: windows path requires a drive root (/c/…); got %q", p)
	}
	return "", fmt.Errorf("fs: relative path %q reached the OS boundary", p)
}

// virtualDir 同时实现 fs.FileInfo 与 fs.DirEntry：虚拟挂载根（"/"）与盘符
// 挂载条目（"C:"、"D:"…）共用的合成目录节点（无磁盘实体，size 恒 0、
// mtime 恒 unix 0，ls 层容忍）。
type virtualDir string

func (v virtualDir) Name() string               { return string(v) }
func (v virtualDir) Size() int64                { return 0 }
func (v virtualDir) Mode() fs.FileMode          { return fs.ModeDir | 0o555 }
func (v virtualDir) ModTime() time.Time         { return time.Unix(0, 0) }
func (v virtualDir) IsDir() bool                { return true }
func (v virtualDir) Sys() any                   { return nil }
func (v virtualDir) Type() fs.FileMode          { return fs.ModeDir }
func (v virtualDir) Info() (fs.FileInfo, error) { return v, nil }

// driveEntries 把盘符列表格式化为虚拟根 ReadDir 条目（纯函数，跨平台可测）：
// 条目名为规范形首段（"c"、"d"…——子路径拼接得 /c、/d 规范形）。
func driveEntries(drives []string) []fs.DirEntry {
	out := make([]fs.DirEntry, len(drives))
	for i, d := range drives {
		out[i] = virtualDir(strings.ToLower(strings.TrimSuffix(d, ":")))
	}
	return out
}

// windowsDrives 探测存在的盘符：C–Z 逐个 stat("X:/")（裸 X: 是盘符当前目录
// 语义，不能用于探测）。返回盘符根原生态列表（"C:"、"D:"…——mount
// （deviceFileRoots）与探测共用；虚拟根 ReadDir 经 driveEntries 转规范形名）。
func windowsDrives() []string {
	var drives []string
	for _, d := range "CDEFGHIJKLMNOPQRSTUVWXYZ" {
		if _, err := os.Stat(string(d) + ":/"); err == nil {
			drives = append(drives, string(d)+":")
		}
	}
	if len(drives) == 0 {
		drives = []string{"C:"}
	}
	return drives
}

func (OSVFS) Stat(name string) (fs.FileInfo, error) {
	if isVirtualRoot(name) {
		return virtualDir("/"), nil
	}
	p, err := toOS(name)
	if err != nil {
		return nil, err
	}
	return os.Stat(p)
}

func (OSVFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if isVirtualRoot(name) {
		return driveEntries(windowsDrives()), nil
	}
	p, err := toOS(name)
	if err != nil {
		return nil, err
	}
	return os.ReadDir(p)
}

func (v OSVFS) ReadFile(name string) ([]byte, error) {
	return v.ReadFileContext(context.Background(), name)
}

func (OSVFS) ReadFileContext(ctx context.Context, name string) ([]byte, error) {
	if ctx == nil {
		return nil, &fs.PathError{Op: "read", Path: name, Err: vfs.ErrInvalid}
	}
	if err := ctx.Err(); err != nil {
		return nil, &fs.PathError{Op: "read", Path: name, Err: err}
	}
	p, err := toOS(name)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, &fs.PathError{Op: "read", Path: name, Err: err}
	}
	return data, nil
}

func (v OSVFS) Open(name string) (vfs.File, error) {
	return v.OpenContext(context.Background(), name)
}

func (v OSVFS) OpenContext(ctx context.Context, name string) (vfs.File, error) {
	if ctx == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: vfs.ErrInvalid}
	}
	if err := ctx.Err(); err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	p, err := toOS(name)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	return &osReadFile{File: file, ctx: ctx, name: name}, nil
}

// osReadFile 只读句柄：读绑定 ctx（取消后读失败），写方法一律 ErrReadOnly。
type osReadFile struct {
	*os.File
	ctx  context.Context
	name string
}

func (f *osReadFile) Read(p []byte) (int, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: err}
	}
	return f.File.Read(p)
}

func (f *osReadFile) ReadAt(p []byte, off int64) (int, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: err}
	}
	return f.File.ReadAt(p, off)
}

func (f *osReadFile) Seek(offset int64, whence int) (int64, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: err}
	}
	return f.File.Seek(offset, whence)
}

func (f *osReadFile) Write([]byte) (int, error) {
	return 0, &fs.PathError{Op: "write", Path: f.name, Err: vfs.ErrReadOnly}
}

func (f *osReadFile) WriteAt([]byte, int64) (int, error) {
	return 0, &fs.PathError{Op: "write", Path: f.name, Err: vfs.ErrReadOnly}
}

func (f *osReadFile) Sync() error { return nil }

func (OSVFS) MkdirAll(name string, perm os.FileMode) error {
	p, err := toOS(name)
	if err != nil {
		return err
	}
	return os.MkdirAll(p, perm)
}

func (OSVFS) RemoveAll(name string) error {
	p, err := toOS(name)
	if err != nil {
		return err
	}
	return os.RemoveAll(p)
}

func (OSVFS) Rename(oldname, newname string) error {
	oldp, err := toOS(oldname)
	if err != nil {
		return err
	}
	newp, err := toOS(newname)
	if err != nil {
		return err
	}
	return os.Rename(oldp, newp)
}

func (OSVFS) Remove(name string) error {
	p, err := toOS(name)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

// CreateContext 打开暂存写句柄：内容先写入目标目录的临时文件，Close 成功才
// 原子替换目标；Abort 丢弃暂存内容。Exclusive 在创建时要求目标不存在，并以
// 硬链接发布（发布前被他人抢占则 ErrExist）；ExpectedHash 在发布前校验当前
// 内容，不匹配返回 ErrConflict。
func (OSVFS) CreateContext(ctx context.Context, name string, options vfs.WriteOptions) (vfs.StagedFile, error) {
	if ctx == nil {
		return nil, &fs.PathError{Op: "create", Path: name, Err: vfs.ErrInvalid}
	}
	if err := ctx.Err(); err != nil {
		return nil, &fs.PathError{Op: "create", Path: name, Err: err}
	}
	if options.Exclusive && options.ExpectedHash != "" {
		return nil, &fs.PathError{Op: "create", Path: name, Err: vfs.ErrInvalid}
	}
	if options.ExpectedHash != "" && !validContentHash(options.ExpectedHash) {
		return nil, &fs.PathError{Op: "create", Path: name, Err: vfs.ErrInvalid}
	}
	p, err := toOS(name)
	if err != nil {
		return nil, err
	}
	perm := options.Perm
	if info, err := os.Stat(p); err == nil {
		if info.IsDir() {
			return nil, &fs.PathError{Op: "create", Path: name, Err: vfs.ErrIsDir}
		}
		if options.Exclusive {
			return nil, &fs.PathError{Op: "create", Path: name, Err: vfs.ErrExist}
		}
		perm = info.Mode().Perm()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if perm == 0 {
		perm = 0o666
	}
	temp, err := os.CreateTemp(filepath.Dir(p), ".vfs-write-")
	if err != nil {
		return nil, err
	}
	if err := temp.Chmod(perm); err != nil {
		temp.Close()
		os.Remove(temp.Name())
		return nil, err
	}
	return &osStagedFile{File: temp, ctx: ctx, name: name, target: p, exclusive: options.Exclusive, expectedHash: options.ExpectedHash}, nil
}

// osStagedFile 暂存写句柄：Close 发布（原子替换），Abort 丢弃；两者幂等。
type osStagedFile struct {
	*os.File
	ctx          context.Context
	name         string
	target       string
	exclusive    bool
	expectedHash string
	done         bool
}

func (f *osStagedFile) Write(p []byte) (int, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, &fs.PathError{Op: "write", Path: f.name, Err: err}
	}
	return f.File.Write(p)
}

func (f *osStagedFile) WriteAt(p []byte, off int64) (int, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, &fs.PathError{Op: "write", Path: f.name, Err: err}
	}
	return f.File.WriteAt(p, off)
}

func (f *osStagedFile) Close() error {
	if f.done {
		return nil
	}
	f.done = true
	err := f.publish()
	if closeErr := f.File.Close(); err == nil {
		err = closeErr
	}
	_ = os.Remove(f.File.Name())
	return err
}

func (f *osStagedFile) publish() error {
	if err := f.ctx.Err(); err != nil {
		return &fs.PathError{Op: "create", Path: f.name, Err: err}
	}
	if f.expectedHash != "" {
		current, err := fileContentHash(f.target)
		if err != nil {
			return err
		}
		if current != f.expectedHash {
			return &fs.PathError{Op: "create", Path: f.name, Err: vfs.ErrConflict}
		}
	}
	if f.exclusive {
		if err := os.Link(f.File.Name(), f.target); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return &fs.PathError{Op: "create", Path: f.name, Err: vfs.ErrExist}
			}
			return err
		}
		return nil
	}
	return os.Rename(f.File.Name(), f.target)
}

func (f *osStagedFile) Abort() error {
	if f.done {
		return nil
	}
	f.done = true
	err := f.File.Close()
	if removeErr := os.Remove(f.File.Name()); err == nil && !errors.Is(removeErr, fs.ErrNotExist) {
		err = removeErr
	}
	return err
}

// WriteFile 整文件写入。
func (v OSVFS) WriteFile(name string, data []byte, perm fs.FileMode) error {
	return v.WriteFileContext(context.Background(), name, data, perm)
}

func (OSVFS) WriteFileContext(ctx context.Context, name string, data []byte, perm fs.FileMode) error {
	if ctx == nil {
		return &fs.PathError{Op: "write", Path: name, Err: vfs.ErrInvalid}
	}
	if err := ctx.Err(); err != nil {
		return &fs.PathError{Op: "write", Path: name, Err: err}
	}
	p, err := toOS(name)
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, perm)
}

// WriteFileIfHash 校验当前内容哈希后整写（进程内串行；外部写入者仍可能在
// 校验与写入之间改动目标——host 执行链的写入都经本进程）。
func (OSVFS) WriteFileIfHash(name, expectedHash string, data []byte, perm fs.FileMode) error {
	if !validContentHash(expectedHash) {
		return &fs.PathError{Op: "write", Path: name, Err: vfs.ErrInvalid}
	}
	p, err := toOS(name)
	if err != nil {
		return err
	}
	current, err := fileContentHash(p)
	if err != nil {
		return err
	}
	if current != expectedHash {
		return &fs.PathError{Op: "write", Path: name, Err: vfs.ErrConflict}
	}
	return os.WriteFile(p, data, perm)
}

// CollectGarbage 没有独立内容垃圾可回收。
func (OSVFS) CollectGarbage(ctx context.Context, olderThan time.Duration) (int, error) {
	if ctx == nil || olderThan < 0 {
		return 0, vfs.ErrInvalid
	}
	return 0, nil
}

// Close 不持有需要释放的资源。
func (OSVFS) Close() error { return nil }

// fileContentHash 返回文件的 sha256:<hex> 内容哈希（与 vfs 条件写同格式）。
func fileContentHash(name string) (string, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func validContentHash(value string) bool {
	const prefix = "sha256:"
	if len(value) != len(prefix)+64 || !strings.HasPrefix(value, prefix) {
		return false
	}
	for _, c := range value[len(prefix):] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Chmod 真实修改权限位（host OS 可持久化执行位——vsh 脚本 chmod +x 生效；
// glue ufsAdapter 经接口断言委派到这里）。
func (OSVFS) Chmod(name string, mode fs.FileMode) error {
	p, err := toOS(name)
	if err != nil {
		return err
	}
	return os.Chmod(p, mode)
}

// filesystemRoots 返回设备文件系统 mount 根列表（deviceFileRoots 专用，
// 原生态路径）。windows：盘符根（C:、D:…）+ 虚拟挂载根 "/"。
func filesystemRoots() []string {
	if runtime.GOOS == "windows" {
		return append(windowsDrives(), "/")
	}
	return []string{"/"}
}
