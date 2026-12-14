package gui

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/veypi/aic-pod/core/cfg"
)

// pageChunkSize 与页面侧 native_page_fs.js 的分块一致。
const pageChunkSize = 256 << 10

// pageStorage 是 /fs/page 的本机落点（<状态根>/page_storage）：页面经 aicHost.fs
// 看到的目录/文件语义与 OPFS 一致，路径与符号链接都限制在该根内。
type pageStorage struct {
	root string

	mu     sync.Mutex
	real   string // 根的真实路径（解析符号链接后），首次用时确定
	writes map[string]*pageWrite
}

type pageWrite struct {
	f      *os.File
	target string
	temp   string
}

func newPageStorage() (*pageStorage, error) {
	dir, err := cfg.StateDir()
	if err != nil {
		return nil, err
	}
	return &pageStorage{root: filepath.Join(dir, "page_storage"), writes: map[string]*pageWrite{}}, nil
}

// call 执行一个 fs 方法；args 是页面侧的位置参数。
func (p *pageStorage) call(method string, args []json.RawMessage) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ok := map[string]any{"ok": true}
	switch method {
	case "stat":
		target, err := p.target(args, 0)
		if err != nil {
			return nil, err
		}
		return p.statOne(target)

	case "list":
		target, err := p.target(args, 0)
		if err != nil {
			return nil, err
		}
		if _, err := p.realExisting(target); err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(target)
		if err != nil {
			return nil, err
		}
		items := []map[string]any{}
		for _, e := range entries {
			item, err := p.statOne(filepath.Join(target, e.Name()))
			if err != nil {
				return nil, err
			}
			if item["kind"] == "file" || item["kind"] == "directory" {
				items = append(items, map[string]any{"name": e.Name(), "kind": item["kind"], "size": item["size"], "mtime": item["mtime"]})
			}
		}
		return map[string]any{"items": items}, nil

	case "mkdir":
		target, err := p.target(args, 0)
		if err != nil {
			return nil, err
		}
		return ok, p.ensureDirectory(target)

	case "create_file":
		target, err := p.target(args, 0)
		if err != nil {
			return nil, err
		}
		if err := p.ensureDirectory(filepath.Dir(target)); err != nil {
			return nil, err
		}
		current, err := p.statOne(target)
		if err != nil {
			return nil, err
		}
		if current["kind"] == "directory" {
			return nil, errors.New("is a directory")
		}
		if current["kind"] == "none" {
			f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
			if err != nil {
				return nil, err
			}
			if err := f.Close(); err != nil {
				return nil, err
			}
		}
		return ok, nil

	case "remove":
		target, err := p.target(args, 0)
		if err != nil {
			return nil, err
		}
		if target == p.root {
			return nil, errors.New("cannot remove page storage root")
		}
		return ok, os.Remove(target) // 目录必须为空；符号链接只删链接本身

	case "read_chunk":
		target, err := p.target(args, 0)
		if err != nil {
			return nil, err
		}
		if _, err := p.realExisting(target); err != nil {
			return nil, err
		}
		offset, err := arg[float64](args, 1)
		if err != nil {
			return nil, err
		}
		length, err := arg[float64](args, 2)
		if err != nil {
			return nil, err
		}
		off := int64(math.Max(0, math.Floor(offset)))
		n := int64(math.Min(pageChunkSize, math.Max(1, math.Floor(length))))
		f, err := os.Open(target)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("is a directory")
		}
		if remaining := info.Size() - off; n > remaining {
			n = remaining
		}
		if n < 0 {
			n = 0
		}
		buf := make([]byte, n)
		read, err := f.ReadAt(buf, off)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return map[string]any{
			"data":  base64.StdEncoding.EncodeToString(buf[:read]),
			"size":  info.Size(),
			"mtime": info.ModTime().UnixMilli(),
		}, nil

	case "begin_write":
		target, err := p.target(args, 0)
		if err != nil {
			return nil, err
		}
		parent := filepath.Dir(target)
		if err := p.ensureDirectory(parent); err != nil {
			return nil, err
		}
		id, err := newUUID()
		if err != nil {
			return nil, err
		}
		temp := filepath.Join(parent, "."+filepath.Base(target)+"."+id+".tmp")
		f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		p.writes[id] = &pageWrite{f: f, target: target, temp: temp}
		return map[string]any{"id": id}, nil

	case "write_chunk":
		id, err := arg[string](args, 0)
		if err != nil {
			return nil, err
		}
		data, err := arg[string](args, 1)
		if err != nil {
			return nil, err
		}
		w := p.writes[id]
		if w == nil {
			return nil, errors.New("invalid page write session")
		}
		if len(data)%4 != 0 || strings.ContainsAny(data, "\r\n") {
			return nil, errors.New("invalid page chunk")
		}
		chunk, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, errors.New("invalid page chunk")
		}
		if len(chunk) > pageChunkSize {
			return nil, errors.New("page chunk too large")
		}
		_, err = w.f.Write(chunk)
		return ok, err

	case "commit_write":
		id, err := arg[string](args, 0)
		if err != nil {
			return nil, err
		}
		w := p.writes[id]
		if w == nil {
			return nil, errors.New("invalid page write session")
		}
		delete(p.writes, id)
		if err := w.f.Sync(); err != nil {
			w.f.Close()
			return nil, err
		}
		if err := w.f.Close(); err != nil {
			return nil, err
		}
		return ok, os.Rename(w.temp, w.target) // 原子替换

	case "abort_write":
		id, err := arg[string](args, 0)
		if err != nil {
			return nil, err
		}
		if w := p.writes[id]; w != nil {
			delete(p.writes, id)
			_ = w.f.Close()
			if err := os.Remove(w.temp); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
		return ok, nil
	}
	return nil, fmt.Errorf("unsupported page storage method: %s", method)
}

// close 放弃所有未提交的写入（应用退出时）。
func (p *pageStorage) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, w := range p.writes {
		delete(p.writes, id)
		_ = w.f.Close()
		_ = os.Remove(w.temp)
	}
}

// target 取第 i 个参数作为页面路径并解析到根下。
func (p *pageStorage) target(args []json.RawMessage, i int) (string, error) {
	value, err := arg[string](args, i)
	if err != nil {
		return "", err
	}
	return p.logical(value)
}

// logical 把页面路径（/a/b）解析到根下的真实路径；拒绝非绝对路径、NUL、. 与 ..。
func (p *pageStorage) logical(value string) (string, error) {
	if !strings.HasPrefix(value, "/") || strings.ContainsRune(value, 0) {
		return "", errors.New("invalid page path")
	}
	resolved := p.root
	for _, part := range strings.Split(value, "/") {
		if part == "" {
			continue
		}
		if part == "." || part == ".." {
			return "", errors.New("invalid page path")
		}
		resolved = filepath.Join(resolved, part)
	}
	if !p.inside(resolved) {
		return "", errors.New("page path escapes storage root")
	}
	return resolved, nil
}

// readFile 读整个文件（files_save 的 page 来源用）。
func (p *pageStorage) readFile(path string) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	target, err := p.logical(path)
	if err != nil {
		return nil, err
	}
	if _, err := p.realExisting(target); err != nil {
		return nil, err
	}
	return os.ReadFile(target)
}

func (p *pageStorage) inside(path string) bool {
	return path == p.root || strings.HasPrefix(path, p.root+string(filepath.Separator))
}

func (p *pageStorage) realRoot() (string, error) {
	if p.real != "" {
		return p.real, nil
	}
	if err := os.MkdirAll(p.root, 0o700); err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(p.root)
	if err != nil {
		return "", err
	}
	p.real = real
	return real, nil
}

func (p *pageStorage) assertRealInside(path string) error {
	base, err := p.realRoot()
	if err != nil {
		return err
	}
	if path != base && !strings.HasPrefix(path, base+string(filepath.Separator)) {
		return errors.New("page path escapes storage root")
	}
	return nil
}

// ensureDirectory 逐级确保 target 是根内的目录：中间段是符号链接时，它的真实目标
// 必须在根内且是目录。
func (p *pageStorage) ensureDirectory(target string) error {
	if !p.inside(target) {
		return errors.New("page path escapes storage root")
	}
	if _, err := p.realRoot(); err != nil {
		return err
	}
	rel, err := filepath.Rel(p.root, target)
	if err != nil {
		return err
	}
	current := p.root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := os.Mkdir(current, 0o700); err != nil {
				return err
			}
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			real, err := filepath.EvalSymlinks(current)
			if err != nil {
				return err
			}
			if err := p.assertRealInside(real); err != nil {
				return err
			}
			linked, err := os.Stat(current)
			if err != nil {
				return err
			}
			if !linked.IsDir() {
				return errors.New("not a directory")
			}
			continue
		}
		if !info.IsDir() {
			return errors.New("not a directory")
		}
	}
	return nil
}

// realExisting 解析已存在目标的真实路径并确认仍在根内。
func (p *pageStorage) realExisting(target string) (string, error) {
	if !p.inside(target) {
		return "", errors.New("page path escapes storage root")
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	if err := p.assertRealInside(real); err != nil {
		return "", err
	}
	return real, nil
}

// statOne 返回 {kind: none|directory|file, size, mtime}；不存在是 none，不是错误。
func (p *pageStorage) statOne(target string) (map[string]any, error) {
	if _, err := p.realExisting(target); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{"kind": "none"}, nil
		}
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{"kind": "none"}, nil
		}
		return nil, err
	}
	switch {
	case info.IsDir():
		return map[string]any{"kind": "directory", "size": 0, "mtime": 0}, nil
	case info.Mode().IsRegular():
		return map[string]any{"kind": "file", "size": info.Size(), "mtime": info.ModTime().UnixMilli()}, nil
	}
	return map[string]any{"kind": "none"}, nil
}

func arg[T any](args []json.RawMessage, i int) (T, error) {
	var v T
	if i >= len(args) {
		return v, fmt.Errorf("missing argument %d", i)
	}
	if err := json.Unmarshal(args[i], &v); err != nil {
		return v, fmt.Errorf("invalid argument %d: %w", i, err)
	}
	return v, nil
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
