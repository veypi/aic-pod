package fsx

// gbfs_adapter.go：把 env.FS（ufs.FS：host = hostfs View，cloud = UFS）适配成
// vsh 的 gbfs.FileSystem，让 fs 的 rg 直接在既有 FS 上跑 vsh 内建 rg。
//
// 只读视图：搜索只用 Open/Stat/ReadDir；写方法一律 ErrPermission。路径原样
// 透传——env.FS 自己就是授权边界（hostfs View 的 roots + 规则表、cloud 的
// QuotaFS/jail），适配器不再加第二层路径政策。
// ufs.FS 没有 Lstat/Readlink/Realpath：Lstat 退化为 Stat（该抽象层本就不暴露
// 符号链接语义），Realpath 用词法归一，Readlink 返回 ErrInvalid（rg 默认不
// 跟随符号链接，只有显式 --follow 才会碰到）。

import (
	"context"
	"io/fs"
	"path"
	"sync"
	"time"

	"github.com/veypi/vigo/contrib/ufs"
	gbfs "github.com/veypi/vsh/fs"
)

type ufsReadOnlyFS struct {
	backing ufs.FS
	mu      sync.Mutex
	cwd     string
}

func newUFSReadOnlyFS(backing ufs.FS) *ufsReadOnlyFS {
	return &ufsReadOnlyFS{backing: backing, cwd: "/"}
}

func (f *ufsReadOnlyFS) clean(name string) string {
	if name == "" {
		return "/"
	}
	if !path.IsAbs(name) {
		f.mu.Lock()
		cwd := f.cwd
		f.mu.Unlock()
		name = path.Join(cwd, name)
	}
	return path.Clean(name)
}

// readOnlyFile 给 fs.File 补上只读 Write，满足 gbfs.File。
type readOnlyFile struct{ fs.File }

func (readOnlyFile) Write([]byte) (int, error) { return 0, fs.ErrPermission }

func (f *ufsReadOnlyFS) Open(_ context.Context, name string) (gbfs.File, error) {
	file, err := f.backing.Open(f.clean(name))
	if err != nil {
		return nil, err
	}
	return readOnlyFile{file}, nil
}

func (f *ufsReadOnlyFS) OpenFile(_ context.Context, name string, _ int, _ fs.FileMode) (gbfs.File, error) {
	return f.Open(context.Background(), name)
}

func (f *ufsReadOnlyFS) Stat(_ context.Context, name string) (fs.FileInfo, error) {
	return f.backing.Stat(f.clean(name))
}

func (f *ufsReadOnlyFS) Lstat(_ context.Context, name string) (fs.FileInfo, error) {
	return f.backing.Stat(f.clean(name))
}

func (f *ufsReadOnlyFS) ReadDir(_ context.Context, name string) ([]fs.DirEntry, error) {
	return f.backing.ReadDir(f.clean(name))
}

func (f *ufsReadOnlyFS) Readlink(_ context.Context, name string) (string, error) {
	return "", &fs.PathError{Op: "readlink", Path: name, Err: fs.ErrInvalid}
}

func (f *ufsReadOnlyFS) Realpath(_ context.Context, name string) (string, error) {
	return f.clean(name), nil
}

func (f *ufsReadOnlyFS) readOnly(op, name string) error {
	return &fs.PathError{Op: op, Path: name, Err: fs.ErrPermission}
}

func (f *ufsReadOnlyFS) Symlink(_ context.Context, _, name string) error {
	return f.readOnly("symlink", name)
}

func (f *ufsReadOnlyFS) Link(_ context.Context, _, name string) error {
	return f.readOnly("link", name)
}

func (f *ufsReadOnlyFS) Chown(_ context.Context, name string, _, _ uint32, _ bool) error {
	return f.readOnly("chown", name)
}

func (f *ufsReadOnlyFS) Chmod(_ context.Context, name string, _ fs.FileMode) error {
	return f.readOnly("chmod", name)
}

func (f *ufsReadOnlyFS) Chtimes(_ context.Context, name string, _, _ time.Time) error {
	return f.readOnly("chtimes", name)
}

func (f *ufsReadOnlyFS) MkdirAll(_ context.Context, name string, _ fs.FileMode) error {
	return f.readOnly("mkdir", name)
}

func (f *ufsReadOnlyFS) Remove(_ context.Context, name string, _ bool) error {
	return f.readOnly("remove", name)
}

func (f *ufsReadOnlyFS) Rename(_ context.Context, _, name string) error {
	return f.readOnly("rename", name)
}

func (f *ufsReadOnlyFS) Getwd() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cwd
}

func (f *ufsReadOnlyFS) Chdir(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !path.IsAbs(name) {
		name = path.Join(f.cwd, name)
	}
	f.cwd = path.Clean(name)
	return nil
}
