// Package hostfs implements the structured fs/1 provider. Bytes are returned as
// session-scoped sources, never as formatted tool text. Unsupported semantics
// are rejected instead of being approximated by a lossy legacy adapter.
package hostfs

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/veypi/aic-pod/core/protocol"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

type Root struct {
	ID, Name, Path string
	Default        bool
}
type Config struct {
	Roots []Root
	// Home is the initial browsing directory, not a filesystem boundary.
	Home *protocol.FSPath
	// OSHome 是 OS 用户主目录（~/.aic 等运行数据定位用；与 Home 的
	// 工作区语义不同源）。nil = fs os_home 方法不可用。
	OSHome *protocol.FSPath
	Bytes  *Bytes
	// Check must consult the current device policy; it must not trust args.
	Check               func(context.Context, Call, string, bool) error
	MaxProxyUploadBytes int64
	MaxDirectoryEntries int
}
type root struct {
	Root
	handle *os.Root
}
type FS struct {
	cfg    Config
	roots  map[string]*root
	mu     sync.Mutex
	closed bool
}

func New(cfg Config) (*FS, error) {
	if cfg.Bytes == nil || cfg.Check == nil || len(cfg.Roots) == 0 {
		return nil, fmt.Errorf("hostfs: roots, byte store and policy check required")
	}
	if cfg.MaxProxyUploadBytes <= 0 {
		cfg.MaxProxyUploadBytes = 64 << 20
	}
	if cfg.MaxDirectoryEntries <= 0 {
		cfg.MaxDirectoryEntries = 10000
	}
	f := &FS{cfg: cfg, roots: map[string]*root{}}
	defaults := 0
	for _, r := range cfg.Roots {
		if !protocol.ValidID(r.ID) || f.roots[r.ID] != nil {
			f.Close()
			return nil, fmt.Errorf("invalid or duplicate root ID")
		}
		if r.Default {
			defaults++
		}
		abs, err := filepath.Abs(r.Path)
		if err == nil {
			abs, err = filepath.EvalSymlinks(abs)
		}
		if err != nil {
			f.Close()
			return nil, err
		}
		r.Path = abs
		handle, err := os.OpenRoot(abs)
		if err != nil {
			f.Close()
			return nil, err
		}
		f.roots[r.ID] = &root{Root: r, handle: handle}
	}
	if defaults != 1 {
		f.Close()
		return nil, fmt.Errorf("hostfs: exactly one default root required")
	}
	if cfg.Home != nil {
		if err := cfg.Home.Validate(runtime.GOOS == "windows"); err != nil || f.roots[cfg.Home.RootID] == nil {
			f.Close()
			return nil, fmt.Errorf("hostfs: invalid home directory")
		}
	}
	if cfg.OSHome != nil {
		if err := cfg.OSHome.Validate(runtime.GOOS == "windows"); err != nil || f.roots[cfg.OSHome.RootID] == nil {
			f.Close()
			return nil, fmt.Errorf("hostfs: invalid os home directory")
		}
	}
	return f, nil
}
func (f *FS) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	for _, r := range f.roots {
		r.handle.Close()
	}
	return nil
}

type pathArgs struct {
	Path        protocol.FSPath `json:"path"`
	Follow      bool            `json:"follow_symlinks,omitempty"`
	Consistency string          `json:"consistency,omitempty"`
}
type listArgs struct {
	Path   protocol.FSPath `json:"path"`
	Limit  int             `json:"limit,omitempty"`
	Cursor string          `json:"cursor,omitempty"`
	Hidden bool            `json:"hidden,omitempty"`
	Sort   string          `json:"sort,omitempty"`
}
type writeArgs struct {
	Path          protocol.FSPath        `json:"path"`
	Source        protocol.FSResourceRef `json:"source"`
	Condition     protocol.FSCondition   `json:"condition"`
	CreateParents bool                   `json:"create_parents,omitempty"`
}
type mkdirArgs struct {
	Path    protocol.FSPath `json:"path"`
	Parents bool            `json:"parents,omitempty"`
	ExistOK bool            `json:"exist_ok,omitempty"`
}
type removeArgs struct {
	Path      protocol.FSPath `json:"path"`
	Recursive bool            `json:"recursive,omitempty"`
	MissingOK bool            `json:"missing_ok,omitempty"`
}

// Handle 是 FS 数据面直调入口（MCP §4.1：fs 载荷 {method, args}
// 直达现有 FS 服务；不再有方法声明/schema 目录层——方法集为协议固定集，
// 普通文件方法与 View 共用 executeParsed 的校验、授权和执行链）。
func (f *FS) Handle(ctx context.Context, caller protocol.Caller, method string, args json.RawMessage) (any, error) {
	call := Call{Caller: caller, Owner: Owner(caller), Command: "fs", Method: method, Args: args}
	if v, ok, err := f.handleBytes(ctx, call); ok {
		return v, err
	}
	return f.Run(ctx, call)
}

func decodeArgs[T any](raw json.RawMessage) (T, error) {
	var p T
	if err := protocol.Decode(raw, &p); err != nil {
		return p, err
	}
	return p, nil
}

// parseArgs 只在 JSON 边界解码一次；业务校验与授权由 executeParsed 统一处理，
// 因而 View 构造的类型化参数不会绕过或重复实现同一套规则。
func parseArgs(method string, raw json.RawMessage) (any, error) {
	switch method {
	case "roots", "home", "os_home":
		return decodeArgs[struct{}](raw)
	case "stat", "read":
		return decodeArgs[pathArgs](raw)
	case "list":
		return decodeArgs[listArgs](raw)
	case "write":
		return decodeArgs[writeArgs](raw)
	case "find":
		return decodeArgs[findArgs](raw)
	case "move", "copy":
		return decodeArgs[moveArgs](raw)
	case "mkdir":
		return decodeArgs[mkdirArgs](raw)
	case "remove":
		return decodeArgs[removeArgs](raw)
	default:
		return nil, protocol.FSFail("unsupported", "Unknown fs method")
	}
}

// authorizeParsed 使用已校验的参数判定授权，不再为取路径另解一份匿名结构。
func (f *FS) authorizeParsed(ctx context.Context, call Call, params any) error {
	switch p := params.(type) {
	case struct{}:
		return nil // Mount metadata grants no access; home checks its actual path.
	case pathArgs:
		return f.authorizeTarget(ctx, call, p.Path, false)
	case listArgs:
		return f.authorizeTarget(ctx, call, p.Path, false)
	case writeArgs:
		return f.authorizeTarget(ctx, call, p.Path, true)
	case findArgs:
		return f.authorizeTarget(ctx, call, p.Path, false)
	case moveArgs:
		if err := f.authorizeTarget(ctx, call, p.Src, call.Method == "move"); err != nil {
			return err
		}
		return f.authorizeTarget(ctx, call, p.Dst, true)
	case mkdirArgs:
		// mkdir -p 的写授权按「实际创建的层级」在执行内逐层判定（mkdirParents
		// 先检后建、拒绝时零副作用）：整目标在此不做写检查——已存在的祖先不
		// 需要写授权，否则 write/curl -o 等补父目录的便利逻辑会把授权要求放大
		// 到容器目录，与 edit/mkdir/remove 只查目标的口径不一致。
		if p.Parents {
			return nil
		}
		return f.authorizeTarget(ctx, call, p.Path, true)
	case removeArgs:
		return f.authorizeTarget(ctx, call, p.Path, true)
	default:
		return protocol.FSFail("unsupported", "Unknown fs method")
	}
}

// authorizeTarget 统一处理单路径授权的 closed 检查与 fault 映射；
// 已解析参数的类型化调用与 JSON 分发共用本函数。
func (f *FS) authorizeTarget(ctx context.Context, call Call, p protocol.FSPath, write bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return protocol.FSFail("expired", "Filesystem closed")
	}
	if _, _, err := f.check(ctx, call, p, write); err != nil {
		return fault(err)
	}
	return nil
}

// ---- 类型化入口（批次 2：View 内部调用与 Run 进入同一具体方法，解除
// 「编码 JSON → 重新解析」的内部回环）----

// validateWriteArgs 是 write 参数的完整校验（JSON 入口与类型化入口共用）。
func validateWriteArgs(p writeArgs) error {
	if err := p.Condition.Validate(); err != nil {
		return err
	}
	if p.CreateParents {
		return protocol.FSFail("unsupported", "Create the parent directory explicitly")
	}
	if p.Source.Kind != "bytes" || !protocol.ValidID(p.Source.ID) || !protocol.ValidID(p.Source.Epoch) {
		return protocol.FSFail("invalid_argument", "Invalid byte source")
	}
	return p.Path.Validate(runtime.GOOS == "windows")
}

func validateMoveArgs(p moveArgs) error {
	if err := p.Condition.Validate(); err != nil {
		return err
	}
	if err := p.Src.Validate(runtime.GOOS == "windows"); err != nil {
		return err
	}
	return p.Dst.Validate(runtime.GOOS == "windows")
}

func validateRemoveArgs(p removeArgs) error {
	return p.Path.Validate(runtime.GOOS == "windows")
}

// validateArgs 是所有类型化参数的唯一业务校验入口。校验顺序与原 JSON
// 入口一致；authorizeParsed 只接收已通过这里校验的参数。
func validateArgs(method string, params any) error {
	switch p := params.(type) {
	case struct{}:
		return nil
	case pathArgs:
		if p.Follow {
			return protocol.FSFail("unsupported", "Following symbolic links is not available")
		}
		if p.Consistency != "" && (method != "read" || p.Consistency != "verified") {
			return protocol.FSFail("unsupported", "Requested read consistency is unavailable")
		}
		return p.Path.Validate(runtime.GOOS == "windows")
	case listArgs:
		if p.Limit < 0 || p.Limit > 1000 || len(p.Cursor) > 2048 {
			return protocol.FSFail("invalid_argument", "Invalid list bounds")
		}
		if p.Sort != "" && p.Sort != "name" {
			return protocol.FSFail("unsupported", "Unsupported directory sort")
		}
		return p.Path.Validate(runtime.GOOS == "windows")
	case writeArgs:
		return validateWriteArgs(p)
	case findArgs:
		if p.Depth < 0 || p.Depth > 64 || p.Limit < 0 || p.Limit > 1000 || len(p.Glob) > 256 || strings.ContainsAny(p.Glob, `/\[]{}`) {
			return protocol.FSFail("invalid_argument", "Invalid find bounds or basename glob")
		}
		return p.Path.Validate(runtime.GOOS == "windows")
	case moveArgs:
		return validateMoveArgs(p)
	case mkdirArgs:
		return p.Path.Validate(runtime.GOOS == "windows")
	case removeArgs:
		return validateRemoveArgs(p)
	default:
		return protocol.FSFail("unsupported", "Unknown fs method")
	}
}

// executeParsed 是 JSON 与 View 类型化调用的唯一业务执行链。
func (f *FS) executeParsed(ctx context.Context, call Call, params any) (any, error) {
	if err := validateArgs(call.Method, params); err != nil {
		return nil, err
	}
	if err := f.authorizeParsed(ctx, call, params); err != nil {
		return nil, err
	}
	return f.runOp(ctx, func() (any, error) { return f.dispatch(ctx, call, params) })
}

// runOp 是已授权调用的执行骨架：互斥、closed/ctx 检查与 fault 映射。
func (f *FS) runOp(ctx context.Context, op func() (any, error)) (value any, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	defer func() {
		if err != nil {
			err = fault(err)
		}
	}()
	if f.closed {
		return nil, protocol.FSFail("expired", "Filesystem closed")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return op()
}

func (f *FS) dispatch(ctx context.Context, call Call, params any) (any, error) {
	switch call.Method {
	case "home":
		p := f.cfg.Home
		if p == nil {
			for _, r := range f.roots {
				if r.Default {
					p = &protocol.FSPath{RootID: r.ID, Segments: []string{}}
					break
				}
			}
		}
		if _, _, err := f.check(ctx, call, *p, false); err != nil {
			return nil, err
		}
		return p, nil
	case "os_home":
		p := f.cfg.OSHome
		if p == nil {
			return nil, protocol.FSFail("unavailable", "OS home is not addressable on this device")
		}
		if _, _, err := f.check(ctx, call, *p, false); err != nil {
			return nil, err
		}
		return p, nil
	case "roots":
		out := make([]protocol.FSRoot, 0, len(f.roots))
		for _, r := range f.roots {
			// A volume may contain allowed descendants even when listing its root
			// is denied. Keep addressing available; each operation checks its path.
			style := "posix"
			if runtime.GOOS == "windows" {
				style = "windows"
			}
			out = append(out, protocol.FSRoot{
				ID: r.ID, Name: r.Name, Default: r.Default,
				NativePath: filepath.ToSlash(r.Path), PathStyle: style,
				Features: protocol.FSRootFeatures{
					Read:             safeReadSupported(),
					Write:            atomicReplaceSupported() && f.cfg.Check(ctx, call, r.Path, true) == nil,
					AtomicReplace:    atomicReplaceSupported(),
					ConditionalWrite: "content_sha256",
				},
				Limits: protocol.FSRootLimits{DirectoryEntries: f.cfg.MaxDirectoryEntries},
			})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return protocol.FSRootsResult{Roots: out}, nil
	}
	switch p := params.(type) {
	case pathArgs:
		return f.readOrStat(ctx, call, p)
	case listArgs:
		return f.list(ctx, call, p)
	case writeArgs:
		return f.write(ctx, call, p)
	case findArgs:
		return f.find(ctx, call, p)
	case moveArgs:
		if call.Method == "copy" {
			return f.copy(ctx, call, p)
		}
		return f.move(ctx, call, p)
	case mkdirArgs:
		return f.mkdir(ctx, call, p)
	case removeArgs:
		return f.remove(ctx, call, p)
	default:
		return nil, protocol.FSFail("unsupported", "Unknown fs method")
	}
}
func fault(err error) error {
	if err == nil {
		return nil
	}
	if f, ok := protocol.FSFault(err); ok {
		return f
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return protocol.FSFail("filesystem_error", "Filesystem operation could not be completed")
}

// joinRoot 拼接 root 内的绝对路径（未解析符号链接的请求形态）。
func joinRoot(r *root, segments []string) string {
	return filepath.Join(append([]string{r.Path}, segments...)...)
}

// relWithin 返回 abs 相对 root 的路径；越出 root 一律 permission_denied。
func relWithin(r *root, abs string) (string, error) {
	rel, err := filepath.Rel(r.Path, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", protocol.FSFail("permission_denied", "Path is outside the filesystem root")
	}
	return rel, nil
}

func (f *FS) check(ctx context.Context, call Call, p protocol.FSPath, write bool) (*root, string, error) {
	r := f.roots[p.RootID]
	if r == nil {
		return nil, "", protocol.FSFail("not_found", "Unknown filesystem root")
	}
	abs := joinRoot(r, p.Segments)
	if err := f.cfg.Check(ctx, call, abs, write); err != nil {
		return nil, "", err
	}
	_, resolved, err := f.locate(p)
	if err != nil {
		return nil, "", err
	}
	if resolved != abs {
		if err = f.cfg.Check(ctx, call, resolved, write); err != nil {
			return nil, "", err
		}
	}
	return r, resolved, nil
}

// locate 是 check 去掉策略门控的部分：根身份校验、父链符号链接解析与
// root 收容。策略判定只在 check 内发生；mkdirParents 的存在性探测走本层，
// 已存在的祖先不因 -p 便利逻辑被要求授权。
func (f *FS) locate(p protocol.FSPath) (*root, string, error) {
	r := f.roots[p.RootID]
	if r == nil {
		return nil, "", protocol.FSFail("not_found", "Unknown filesystem root")
	}
	current, err := os.Stat(r.Path)
	if err != nil {
		return nil, "", err
	}
	opened, err := r.handle.Stat(".")
	if err != nil {
		return nil, "", err
	}
	if !os.SameFile(current, opened) {
		return nil, "", protocol.FSFail("expired", "Filesystem root identity changed")
	}
	resolved := joinRoot(r, p.Segments)
	if len(p.Segments) > 0 {
		resolved, err = resolveParentPath(resolved)
		if err != nil {
			return nil, "", err
		}
	}
	if _, err := relWithin(r, resolved); err != nil {
		return nil, "", err
	}
	return r, resolved, nil
}

// probe 是 mkdirParents 的存在性探测：返回末段最终信息（跟随符号链接——
// mkdir -p 穿过已存在的链接层级），不做策略门控。探测只决定「哪几级缺失」；
// 创建动作自身仍经 check（写）逐层判定。
func (f *FS) probe(p protocol.FSPath) (fs.FileInfo, error) {
	r, resolved, err := f.locate(p)
	if err != nil {
		return nil, err
	}
	h, name, err := parent(r, resolved)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	info, err := h.Lstat(name)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return info, err
	}
	full, err := filepath.EvalSymlinks(resolved)
	if err != nil {
		return nil, err
	}
	if _, err := relWithin(r, full); err != nil {
		return nil, err
	}
	h2, name2, err := parent(r, full)
	if err != nil {
		return nil, err
	}
	defer h2.Close()
	return h2.Lstat(name2)
}

// Resolve existing parent aliases (for example macOS /var -> /private/var).
// The final component is never followed: remove/move still act on the link itself.
// Missing suffixes remain exact so mkdir/copy admission can validate new paths.
func resolveParentPath(abs string) (string, error) {
	parent := filepath.Dir(abs)
	tail := []string{filepath.Base(abs)}
	for {
		resolved, err := filepath.EvalSymlinks(parent)
		if err == nil {
			return filepath.Join(append([]string{resolved}, tail...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || parent == filepath.Dir(parent) {
			return "", err
		}
		tail = append([]string{filepath.Base(parent)}, tail...)
		parent = filepath.Dir(parent)
	}
}

// Pin the already resolved and authorized path without following any more links.
// Replacements with symlinks between resolution and open are rejected.
func parent(r *root, abs string) (*os.Root, string, error) {
	rel, err := relWithin(r, abs)
	if err != nil {
		return nil, "", err
	}
	h, err := r.handle.OpenRoot(".")
	if err != nil {
		return nil, "", err
	}
	if rel == "." {
		return h, ".", nil
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for _, part := range parts[:len(parts)-1] {
		info, e := h.Lstat(part)
		if e != nil {
			h.Close()
			return nil, "", e
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			h.Close()
			return nil, "", protocol.FSFail("source_changed", "Directory changed during lookup")
		}
		next, e := h.OpenRoot(part)
		if e != nil {
			h.Close()
			return nil, "", e
		}
		actual, e := next.Stat(".")
		h.Close()
		if e != nil || !os.SameFile(info, actual) {
			next.Close()
			return nil, "", protocol.FSFail("source_changed", "Directory changed during lookup")
		}
		h = next
	}
	return h, parts[len(parts)-1], nil
}
func entry(p protocol.FSPath, info fs.FileInfo) protocol.FSEntry {
	kind := "other"
	var size *int64
	// dirLink：Windows 上指向目录的 reparse（junction/目录符号链接）按目录归类——
	// Go 对 surrogate 型 reparse 不设目录位，不归一会在前端显示成伪文件。
	if info.IsDir() || dirLink(info) {
		kind = "directory"
	} else if info.Mode()&os.ModeSymlink != 0 {
		kind = "symlink"
	} else if info.Mode().IsRegular() {
		kind = "file"
		n := info.Size()
		size = &n
	}
	media := ""
	if kind == "file" {
		media = mime.TypeByExtension(filepath.Ext(info.Name()))
		if media == "" {
			media = "application/octet-stream"
		}
	}
	return protocol.FSEntry{Path: p, Name: info.Name(), Kind: kind, Size: size, ModifiedAt: info.ModTime().UTC().Format(time.RFC3339Nano), MediaType: media}
}

// fileStamp 只在单次读取/目录操作内部检测对象变化，不对外暴露，也不是保存版本。
func fileStamp(info fs.FileInfo) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%s", info.Size(), info.ModTime().UnixNano(), info.Mode(), fileIdentity(info))))
	return hex.EncodeToString(sum[:])
}

// fileContentHash 只服务于前端可选的条件覆盖；普通写入和 AI fs 工具不算它。
func fileContentHash(root *os.Root, name string) (string, error) {
	file, err := openRegular(root, name)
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
func (f *FS) readOrStat(ctx context.Context, call Call, p pathArgs) (any, error) {
	r, abs, err := f.check(ctx, call, p.Path, false)
	if err != nil {
		return nil, err
	}
	h, name, err := parent(r, abs)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	info, err := h.Lstat(name)
	if err != nil {
		return nil, err
	}
	e := entry(p.Path, info)
	stamp := fileStamp(info)
	if call.Method == "stat" {
		return e, nil
	}
	if !info.Mode().IsRegular() {
		return nil, protocol.FSFail("unsupported", "read requires a regular file, not a directory or link")
	}
	file, err := openRegular(h, name)
	if err != nil {
		return nil, err
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) || fileStamp(actual) != stamp {
		file.Close()
		return nil, protocol.FSFail("source_changed", "File changed while being opened")
	}
	requested := joinRoot(r, p.Path.Segments)
	src, err := f.cfg.Bytes.AddFileFor(call.Owner, call.creator(), file, info.Size(), e.MediaType, func(ctx context.Context) error {
		if err := f.cfg.Check(ctx, call, requested, false); err != nil {
			return err
		}
		if err := f.cfg.Check(ctx, call, abs, false); err != nil {
			return err
		}
		now, err := file.Stat()
		if err != nil {
			return err
		}
		if fileStamp(now) != stamp {
			return protocol.FSFail("source_changed", "File changed during range read")
		}
		// 路径对象与句柄对象必须是同一对象（替换/删除即失效）。unix 的文件戳变化
		// 由 ctime（unlink 递增）承担；Windows 的 CreationTime/属性不随替换变化，
		// 需显式 SameFile 校验，否则旧句柄会继续提供已被替换对象的旧内容。
		current, err := os.Lstat(requested)
		if err != nil || !os.SameFile(current, now) {
			return protocol.FSFail("source_changed", "File replaced during range read")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return src, nil
}

type cursor struct {
	Query    string `json:"q"`
	Revision string `json:"r"`
	Offset   int    `json:"o"`
}

// Directory browsing may follow a directory alias, but authorizes both names
// and opens the resolved target through pinned, no-follow directory handles.
func (f *FS) directory(ctx context.Context, call Call, p protocol.FSPath, write bool) (*os.Root, fs.FileInfo, error) {
	r, abs, err := f.check(ctx, call, p, write)
	if err != nil {
		return nil, nil, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, nil, err
	}
	if err = f.cfg.Check(ctx, call, resolved, write); err != nil {
		return nil, nil, err
	}
	h, name, err := parent(r, resolved)
	if err != nil {
		return nil, nil, err
	}
	defer h.Close()
	info, err := h.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, protocol.FSFail("invalid_argument", "A directory is required")
	}
	dir, err := h.OpenRoot(name)
	if err != nil {
		return nil, nil, err
	}
	actual, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		dir.Close()
		return nil, nil, protocol.FSFail("source_changed", "Directory changed during lookup")
	}
	return dir, info, nil
}

func (f *FS) list(ctx context.Context, call Call, p listArgs) (any, error) {
	dir, info, err := f.directory(ctx, call, p.Path, false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	file, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	entries, err := file.ReadDir(f.cfg.MaxDirectoryEntries + 1)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(entries) > f.cfg.MaxDirectoryEntries {
		return nil, protocol.FSFail("overloaded", "Directory exceeds this backend's enumeration limit")
	}
	revision := fileStamp(info)
	queryRaw, _ := json.Marshal(struct {
		Path   protocol.FSPath
		Hidden bool
	}{p.Path, p.Hidden})
	queryHash := sha256.Sum256(queryRaw)
	query := hex.EncodeToString(queryHash[:])
	start := 0
	if p.Cursor != "" {
		raw, e := base64.RawURLEncoding.DecodeString(p.Cursor)
		var c cursor
		if e != nil || protocol.Decode(raw, &c) != nil || c.Query != query || c.Revision != revision || c.Offset < 0 {
			return nil, protocol.FSFail("cursor_invalid", "Directory cursor is stale or has different options")
		}
		start = c.Offset
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	out := make([]protocol.FSEntry, 0, min(len(entries), 1000))
	visible := 0
	limit := p.Limit
	if limit == 0 {
		limit = 100
	}
	next := ""
	for _, item := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// 隐藏条目与点开头同口径：hidden 未开时不显示——Windows 隐藏属性
		// （NTUSER.DAT、pagefile.sys、旧版兼容联结等）零访问成本取目录扫描元数据。
		if !p.Hidden && (strings.HasPrefix(item.Name(), ".") || entryHidden(item)) {
			continue
		}
		cp := child(p.Path, item.Name())
		if _, _, e := f.check(ctx, call, cp, false); e != nil {
			continue
		}
		if visible < start {
			visible++
			continue
		}
		if len(out) == limit {
			raw, _ := json.Marshal(cursor{Query: query, Revision: revision, Offset: visible})
			next = base64.RawURLEncoding.EncodeToString(raw)
			break
		}
		stat, e := dir.Lstat(item.Name())
		if e != nil {
			// Windows 上部分条目（系统联结、pagefile/注册表等独占文件）可枚举但拒绝
			// 打开——单条不可 stat 不应让整个目录列举失败：回退目录扫描自带的元数据
			// （无需再访问条目），连它都拿不到才跳过该条。
			if scanned, se := item.Info(); se == nil {
				stat = scanned
			} else {
				continue
			}
		}
		out = append(out, entry(cp, stat))
		visible++
	}
	after, err := dir.Stat(".")
	if err != nil {
		return nil, err
	}
	if fileStamp(after) != revision {
		return nil, protocol.FSFail("cursor_invalid", "Directory changed during enumeration")
	}
	return protocol.FSListResult{Entries: out, NextCursor: next, Revision: revision}, nil
}
func (f *FS) write(ctx context.Context, call Call, p writeArgs) (any, error) {
	if len(p.Path.Segments) == 0 {
		return nil, protocol.FSFail("permission_denied", "Cannot replace a root")
	}
	if !atomicReplaceSupported() {
		return nil, protocol.FSFail("unsupported", "Atomic replacement is unavailable")
	}
	r, abs, err := f.check(ctx, call, p.Path, true)
	if err != nil {
		return nil, err
	}
	src, err := f.cfg.Bytes.Describe(call.Owner, p.Source)
	if err != nil {
		return nil, err
	}
	if !src.Immutable {
		return nil, protocol.FSFail("invalid_argument", "write requires a sealed immutable byte source")
	}
	h, name, err := parent(r, abs)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	existing, err := h.Lstat(name)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	oldHash := ""
	// 新文件默认 0644（与 umask-022 工具链一致——git/编辑器同仓产物不再
	// 出现 600/644 混排）；替换已存在文件时保留原 mode。staging 临时文件
	// 仍 0600（瞬态私有，提交前 chmod 到最终 mode）。
	mode := fs.FileMode(0o644)
	if exists {
		if !existing.Mode().IsRegular() {
			return nil, protocol.FSFail("unsupported", "Cannot replace a directory or link")
		}
		mode = existing.Mode().Perm()
		if p.Condition.Hash != "" {
			oldHash, err = fileContentHash(h, name)
			if err != nil {
				return nil, err
			}
		}
	}
	if err = p.Condition.Check(exists, oldHash); err != nil {
		return nil, err
	}
	temp := protocol.NewID(".aic-write-")
	file, err := h.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() { file.Close(); h.Remove(temp) }()
	if err = f.cfg.Bytes.Copy(ctx, call.Owner, p.Source, 0, nil, file); err != nil {
		return nil, err
	}
	if err = file.Chmod(mode); err != nil {
		return nil, err
	}
	if err = file.Sync(); err != nil {
		return nil, err
	}
	// Windows finalizes last-write time when the writable handle closes. Keep
	// a read handle to the same object so the subsequent commit still uses a
	// pinned, verified staging file.
	if runtime.GOOS == "windows" {
		reader, err := openRegular(h, temp)
		if err != nil {
			return nil, err
		}
		staged, statErr := file.Stat()
		opened, openErr := reader.Stat()
		if statErr != nil || openErr != nil || !os.SameFile(staged, opened) {
			reader.Close()
			return nil, protocol.FSFail("source_changed", "Staging file changed before commit")
		}
		closeErr := file.Close()
		file = reader
		if closeErr != nil {
			return nil, closeErr
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if _, _, err = f.check(ctx, call, p.Path, true); err != nil {
		return nil, err
	}
	if err = f.cfg.Check(ctx, call, abs, true); err != nil {
		return nil, err
	}
	current, err := h.Lstat(name)
	currentHash := ""
	currentExists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if currentExists {
		if !current.Mode().IsRegular() {
			if p.Condition.Hash != "" {
				return nil, protocol.FSFail("file_hash_conflict", "Destination type changed")
			}
			return nil, protocol.FSFail("source_changed", "Destination type changed")
		}
		if p.Condition.Hash != "" {
			currentHash, err = fileContentHash(h, name)
			if err != nil {
				return nil, err
			}
		}
	}
	if err = p.Condition.Check(currentExists, currentHash); err != nil {
		return nil, err
	}
	// Atomic no-replace works without hard-link support (e.g. Windows FAT
	// volumes) and cannot overwrite a destination created after preflight.
	if p.Condition.Absent {
		dir, openErr := h.Open(".")
		if openErr != nil {
			return nil, openErr
		}
		err = renameNoReplace(int(dir.Fd()), temp, int(dir.Fd()), name)
		dir.Close()
	} else {
		err = h.Rename(temp, name)
	}
	if err != nil {
		return nil, err
	}
	// Cancellation after commit must not turn a completed save into a retry.
	info, err := file.Stat()
	if err != nil {
		e := protocol.FSFail("filesystem_error", "File committed but metadata could not be read")
		e.Effect = "partial"
		return nil, e
	}
	e := entry(p.Path, info)
	e.Name = name
	return e, nil
}
func (f *FS) mkdir(ctx context.Context, call Call, p mkdirArgs) (any, error) {
	if p.Parents {
		return f.mkdirParents(ctx, call, p)
	}
	if len(p.Path.Segments) == 0 {
		return nil, protocol.FSFail("permission_denied", "Cannot create a root")
	}
	r, abs, err := f.check(ctx, call, p.Path, true)
	if err != nil {
		return nil, err
	}
	h, name, err := parent(r, abs)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	// 新目录默认 0755（同上，与 umask-022 工具链一致）。
	err = h.Mkdir(name, 0o755)
	if err != nil && !(p.ExistOK && errors.Is(err, fs.ErrExist)) {
		return nil, err
	}
	info, err := h.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, protocol.FSFail("already_exists", "Destination is not a directory")
	}
	return entry(p.Path, info), nil
}
func (f *FS) remove(ctx context.Context, call Call, p removeArgs) (any, error) {
	if p.Recursive {
		return f.removeTree(ctx, call, p)
	}
	if len(p.Path.Segments) == 0 {
		return nil, protocol.FSFail("permission_denied", "Cannot remove a root")
	}
	r, abs, err := f.check(ctx, call, p.Path, true)
	if err != nil {
		return nil, err
	}
	h, name, err := parent(r, abs)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	_, err = h.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && p.MissingOK {
		return protocol.FSRemoveResult{Removed: false}, nil
	}
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = h.Remove(name); err != nil {
		return nil, err
	}
	path := p.Path
	return protocol.FSRemoveResult{Removed: true, Path: &path}, nil
}

type Call struct {
	Caller                 protocol.Caller
	Owner, Command, Method string
	Args                   json.RawMessage
}

func Owner(c protocol.Caller) string {
	h := sha256.Sum256([]byte(c.Subject + "\x00" + c.Origin))
	return hex.EncodeToString(h[:16])
}

// Creator identifies the connection that created a byte source. It is separate
// from Owner so one RTC disconnect cannot reclaim another RTC/NATS request's sources.
func Creator(c protocol.Caller) string {
	h := sha256.Sum256([]byte(c.Subject + "\x00" + c.Origin + "\x00" + c.ConnectionID))
	return hex.EncodeToString(h[:16])
}

func (c Call) creator() string {
	if c.Caller.ConnectionID == "" {
		return c.Owner
	}
	return Creator(c.Caller)
}
func (f *FS) Run(ctx context.Context, call Call) (any, error) {
	if call.Command != "fs" {
		return nil, protocol.FSFail("unsupported", "Command is not registered")
	}
	params, err := parseArgs(call.Method, call.Args)
	if err != nil {
		return nil, err
	}
	return f.executeParsed(ctx, call, params)
}
