// Package indexer provides the Pod-resident filename index.
// It is an optimization only: callers still apply their filesystem policy.
package indexer

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
	"github.com/veypi/aic-pod/exec/walkrules"
	"github.com/veypi/vsh/commands"
)

// maxIndexedFiles 限制文件名集合的常驻规模。超过上限后整个索引根不可用，
// 调用方必须实时走查；不能发布部分文件名集合，否则会漏文件。
const maxIndexedFiles = 200000

// indexSkipDirs 是**无条件**不进索引的目录名：只有隐藏目录。
//
// 依赖树与构建产物（node_modules/vendor/dist/build/target/coverage/…）**不在**
// 这里——它们由 walkrules 接管（libs/walkrules），口径必须与 fsx 实时走查
// 完全一致：按名字一刀切会误伤用户自己的同名业务目录（dist/build/target/
// coverage 正是这类名字，见 walkrules.DefaultIgnoreDirs）。
//
// 隐藏目录必须无条件跳：--hidden 查询会退回实时走查（见 Candidates），索引若
// 收录了 .git/.worktrees 就会让那些查询的候选集与走查不一致。.worktrees 实测
// 有 19998 个文件（占可索引文件的 36%），全收进索引只是白占内存——rg 默认
// 不搜它们。
var indexSkipDirs = map[string]bool{
	".git": true, ".svn": true, ".hg": true, ".bzr": true,
	".worktrees": true, ".idea": true, ".vscode": true, ".cache": true,
}

type Config struct {
	Roots []string
	Logf  func(format string, args ...any)
	// Rules 是目录跳过规则（libs/walkrules 的三条：隐藏目录、自定义忽略
	// 目录、规模限制）。零值 = 用库内缺省。
	//
	// 它必须与 fsx 走查用同一份配置：两侧口径不一致时，索引的候选集会
	// 漏掉走查会搜到的文件（2026-11-29 实测：vhtml/dist 里 3 个文件漏掉）。
	Rules walkrules.Config
}

type Service struct {
	ctx      context.Context
	cancel   context.CancelFunc
	logf     func(string, ...any)
	roots    []*indexRoot
	revision atomic.Uint64
	wg       sync.WaitGroup
}

type indexEvent struct {
	Name string
}

type indexWatcher interface {
	Add(string) error
	Close() error
	Events() <-chan indexEvent
	Errors() <-chan error
}

type indexRoot struct {
	service *Service
	path    string
	native  string
	watcher indexWatcher

	mu    sync.RWMutex
	files map[string]struct{}
	// skipped 是本轮因跳过规则而未收录的目录（相对 root 的路径 + 原因）。
	// 搜索结果靠它留痕：被跳过的目录里的文件没被搜到/索引到，用户得知道。
	skipped  []walkrules.Skip
	ready    bool
	building bool
	dirty    bool
	closed   bool
	// overflow 表示文件数超过上限。此时 files 只是部分集合，不能对外服务。
	overflow bool
	// rules 是目录跳过规则（与 fsx 走查同口径）。
	rules walkrules.Config
}

// relUnder 返回 native 相对索引根的相对路径（斜杠分隔）。
//
// 索引根与调用方给的路径可能不是同一前缀（macOS：/var 与 /private/var 是同一
// 目录的两个名字，watcher 报解析后的路径，调用方可能给未解析的别名）——直接
// filepath.Rel 会算出 "../../.." 这种跨根相对路径，导致深度虚高（把正常目录
// 误判为“超深”而跳过）、canonical 键算错（2026-11-30 实测：新建 build/ 在
// 增量路径里搜不到）。因此 Rel 失败或结果带 ".." 时，先解析符号链接再算。
func (r *indexRoot) relUnder(native string) (string, bool) {
	rel, err := filepath.Rel(r.native, native)
	if err == nil {
		if rel == "." {
			return ".", true
		}
		if !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel), true
		}
	}
	resolved, rerr := filepath.EvalSymlinks(native)
	if rerr != nil {
		return "", false
	}
	rel, err = filepath.Rel(r.native, resolved)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	if rel == "." {
		return ".", true
	}
	return filepath.ToSlash(rel), true
}

func New(cfg Config) (*Service, error) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{ctx: ctx, cancel: cancel, logf: cfg.Logf}
	if s.logf == nil {
		s.logf = func(string, ...any) {}
	}
	seen := make(map[string]bool)
	for _, configured := range cfg.Roots {
		canonical, native, err := canonicalRoot(configured)
		if err != nil {
			cancel()
			return nil, err
		}
		if canonical == "" {
			continue
		}
		key := canonical
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		// Resolve only the disk walk root. Public candidates keep the configured
		// path so /tmp and other symlinked roots retain their caller-facing form.
		if resolved, err := filepath.EvalSymlinks(native); err == nil {
			native = resolved
		}
		watcher, err := newIndexWatcher(native)
		if err != nil {
			s.Close()
			return nil, err
		}
		r := &indexRoot{service: s, path: canonical, native: native, watcher: watcher}
		r.rules = cfg.Rules.Normalize()
		s.roots = append(s.roots, r)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			r.watch()
		}()
		r.rebuild()
	}
	return s, nil
}

func canonicalRoot(name string) (string, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", "", nil
	}
	if runtime.GOOS == "windows" {
		if !strings.HasPrefix(name, "/") {
			abs, err := filepath.Abs(name)
			if err != nil {
				return "", "", err
			}
			name = abs
		}
		canonical := protocol.NormalizeHostPath(filepath.ToSlash(name))
		native, err := protocol.HostPathToOS(canonical, os.TempDir())
		return canonical, native, err
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", "", err
	}
	canonical := path.Clean(filepath.ToSlash(abs))
	native := filepath.FromSlash(canonical)
	// native 走**解析过符号链接**的路径：macOS 上 /var 与 /private/var 是同一
	// 目录的两个名字，watcher 事件报的是解析后的路径。native 若用未解析的
	// 别名，Rel(native, 事件路径) 会算出 "../../.." → 深度虚高、canonical
	// 键算错（2026-11-30 实测：增量路径把新建目录误判为“超深”而跳过）。
	if resolved, rerr := filepath.EvalSymlinks(native); rerr == nil {
		native = resolved
	}
	return canonical, native, nil
}

// IndexRevision changes whenever any indexed tree changes. Search-layer caches
// can use it to invalidate derived ignore rules without a time-based staleness.
func (s *Service) IndexRevision() uint64 {
	if s == nil {
		return 0
	}
	return s.revision.Load()
}

func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.cancel()
	for _, root := range s.roots {
		root.mu.Lock()
		root.closed = true
		root.ready = false
		root.mu.Unlock()
		_ = root.watcher.Close()
	}
	s.wg.Wait()
	return nil
}

// Candidates implements commands.FileIndex. An unavailable, incomplete or
// out-of-scope index returns ok=false so the caller performs its ordinary live walk.
func (s *Service) Candidates(ctx context.Context, query commands.FileIndexQuery) ([]string, bool) {
	if s == nil || ctx.Err() != nil {
		return nil, false
	}
	root := s.findRoot(query.Root)
	if root == nil || root.skippedPath(query.Root) {
		return nil, false
	}
	root.mu.RLock()
	defer root.mu.RUnlock()
	if !root.ready || root.closed || root.overflow {
		return nil, false
	}
	if query.IncludeHidden {
		// 索引不收录隐藏目录（.git/.worktrees 等，见 indexSkipDirs），而
		// rg --hidden 会搜它们。用索引做候选会把那些文件整个漏掉——
		// 宁可退回实时走查，也不能给错结果。
		return nil, false
	}
	scope, ok := newIndexScope(query.Root)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(root.files))
	for name := range root.files {
		if scope.visible(name) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, true
}

func (s *Service) findRoot(target string) *indexRoot {
	target = path.Clean(target)
	var selected *indexRoot
	for _, root := range s.roots {
		if pathWithin(root.path, target) && (selected == nil || len(root.path) > len(selected.path)) {
			selected = root
		}
	}
	return selected
}

func indexWalkError(name, root string, _ fs.DirEntry, err error) error {
	if name != root && (errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist)) {
		return nil
	}
	return err
}

func indexRelative(root, name string) (string, bool) {
	root = path.Clean(root)
	name = path.Clean(name)
	if !pathWithin(root, name) {
		return "", false
	}
	if len(name) == len(root) {
		return ".", true
	}
	prefix := strings.TrimSuffix(root, "/") + "/"
	if len(name) <= len(prefix) {
		return "", false
	}
	return name[len(prefix):], true
}

// skippedPath 报告路径是否落在被跳过的目录里（增量路径与查询范围判定用）。
//
// 口径与全量构建一致：隐藏目录无条件跳（indexSkipDirs），其余按 walkrules
// 的忽略目录与深度规则判——依赖树与构建产物由 walkrules 接管，与 fsx 走查
// 同源，不再另有一份硬编码名单。
func (r *indexRoot) skippedPath(name string) bool {
	rel, ok := indexRelative(r.path, name)
	if !ok || rel == "." {
		return false
	}
	for i, component := range strings.Split(rel, "/") {
		if indexSkipDirs[component] {
			return true
		}
		if r.rules.Dir(component, i+1, 0, false).Skip {
			return true
		}
	}
	return false
}

// relHasHiddenComponent 报告相对路径里有隐藏组件（点开头）。
//
// 手写扫描而非 strings.Split：文件列举要对索引里每个文件做一次判定，
// Split 每次都分配一个切片。
func relHasHiddenComponent(rel string) bool {
	for len(rel) > 0 {
		component := rel
		if i := strings.IndexByte(rel, '/'); i >= 0 {
			component, rel = rel[:i], rel[i+1:]
		} else {
			rel = ""
		}
		if strings.HasPrefix(component, ".") {
			return true
		}
	}
	return false
}

// indexScope 是一次查询的范围判定：预先算好根前缀，避免逐文件做
// path.Clean / pathWithin。
type indexScope struct {
	root   string // 规范化后的查询根
	prefix string // root + "/"
	fold   bool   // Windows 下路径大小写不敏感
}

func newIndexScope(root string) (indexScope, bool) {
	cleaned := path.Clean(root)
	if cleaned == "" {
		return indexScope{}, false
	}
	return indexScope{
		root:   cleaned,
		prefix: strings.TrimSuffix(cleaned, "/") + "/",
		fold:   runtime.GOOS == "windows",
	}, true
}

// visible 报告 name 是否在查询范围内且不含隐藏组件。
func (s indexScope) visible(name string) bool {
	if len(name) == len(s.root) {
		if s.fold {
			return strings.EqualFold(name, s.root)
		}
		return name == s.root
	}
	if len(name) <= len(s.prefix) {
		return false
	}
	if s.fold {
		if !strings.EqualFold(name[:len(s.prefix)], s.prefix) {
			return false
		}
	} else if !strings.HasPrefix(name, s.prefix) {
		return false
	}
	return !relHasHiddenComponent(name[len(s.prefix):])
}

func pathWithin(root, name string) bool {
	root = path.Clean(root)
	name = path.Clean(name)
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
		name = strings.ToLower(name)
	}
	if root == "/" {
		return strings.HasPrefix(name, "/")
	}
	return name == root || strings.HasPrefix(name, strings.TrimSuffix(root, "/")+"/")
}

func (r *indexRoot) rebuild() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	if r.building {
		r.dirty = true
		r.mu.Unlock()
		return
	}
	r.building = true
	r.ready = false
	r.mu.Unlock()
	r.service.wg.Add(1)
	go func() {
		defer r.service.wg.Done()
		r.build()
	}()
}

func (r *indexRoot) build() {
	files := make(map[string]struct{})
	var skipped []walkrules.Skip
	overflow := false
	err := filepath.WalkDir(r.native, func(native string, entry fs.DirEntry, err error) error {
		if err != nil {
			// 根目录读不了 = 索引根本建不起来：这是致命错误，必须让 build
			// 失败（否则会发布一个空索引并声称"已就绪"，让 rg 误以为
			// "没有匹配"而不是"索引不可用"）。
			if native == r.native {
				return err
			}
			// 条目级错误（断链/权限/竞态删除/目录读不了）一律跳过，不让整次
			// build 失败。build 失败意味着本轮索引整体不发布（ready 保持 false），
			// 而 watcher 事件会持续触发重建 → 每次都全量走盘：
			// 2026-11-29 实测一个坏条目就能让 pod 陷入重建循环（CPU 18 核满载、
			// 堆反复重建到 112GB）。
			if entry != nil && entry.IsDir() {
				return fs.SkipDir // 目录读不了：跳过整棵子树
			}
			return nil // 单个文件读不了：跳过该条目
		}
		if err := r.service.ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			// 三条跳过规则（libs/walkrules）：隐藏目录 / 自定义忽略目录 /
			// 规模限制（子节点数、深度）。与 fsx 走查同口径——两侧不一致时
			// 索引候选集会漏掉走查会搜到的文件。
			//
			// 规模限制：广度看该目录自己的条目数；**深度不在这里判**——
			// 深度上限相对**搜索根**（用户在 ~/aic 里搜就从 ~/aic 起算），索引
			// 是按索引根预建的，按索引根判会把深层目录整棵丢掉。查询侧按查询
			// 根判定（fsx/rg_index.go 的 DepthAllowed）。
			if native != r.native {
				if decision := r.rules.Dir(entry.Name(), 0, 0, false); decision.Skip {
					skipped = append(skipped, walkrules.Skip{
						Path:   r.canonical(native),
						Reason: decision.Reason,
						Detail: decision.Detail,
					})
					return fs.SkipDir
				}
			}
			children := 0
			if subs, err := os.ReadDir(native); err == nil {
				children = len(subs)
			}
			if native != r.native {
				// 规模限制看的是**当前目录自己**的条目数（广度）；深度由查询侧
				// 按搜索根判定（见上）。
				if decision := r.rules.Scale(0, children); decision.Skip {
					skipped = append(skipped, walkrules.Skip{
						Path:   r.canonical(native),
						Reason: decision.Reason,
						Detail: decision.Detail,
					})
					return fs.SkipDir
				}
			}
			// An inaccessible directory is skipped by rg as well. Other watcher
			// failures must not publish a ready index: missed events would turn
			// into false negatives, so fall back to live rg.
			if err := r.watcher.Add(native); err != nil {
				if native != r.native && (errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist)) {
					return fs.SkipDir
				}
				return err
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		if len(files) >= maxIndexedFiles {
			// 部分文件名集合不能对外服务，否则文件列举会漏结果。
			overflow = true
			return nil
		}
		files[r.canonical(native)] = struct{}{}
		return nil
	})
	if err != nil && r.service.ctx.Err() == nil {
		r.service.logf("index: build %s: %v", r.path, err)
	}

	r.mu.Lock()
	if err == nil && !r.closed {
		if overflow && !r.overflow {
			r.service.logf("index: %s reached its file budget; file listing falls back to live walk", r.path)
		}
		r.files = files
		r.skipped = skipped
		r.ready = true
		r.overflow = overflow
		r.service.revision.Add(1)
	}
	r.building = false
	again := r.dirty && !r.closed
	r.dirty = false
	if again {
		r.building = true
		r.ready = false
	}
	r.mu.Unlock()
	if again {
		r.service.wg.Add(1)
		go func() {
			defer r.service.wg.Done()
			r.build()
		}()
	}
}

func (r *indexRoot) canonical(native string) string {
	rel, ok := r.relUnder(native)
	if !ok || rel == "." {
		return r.path
	}
	return path.Join(r.path, rel)
}

func (r *indexRoot) watch() {
	changes := make(map[string]struct{})
	var timer *time.Timer
	var pending <-chan time.Time
	for {
		select {
		case <-r.service.ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case _, ok := <-r.watcher.Errors():
			if !ok {
				return
			}
			r.rebuild()
		case event, ok := <-r.watcher.Events():
			if !ok {
				return
			}
			r.mu.Lock()
			building := r.building
			if building {
				r.dirty = true
			}
			r.mu.Unlock()
			if building {
				continue
			}
			changes[event.Name] = struct{}{}
			if timer == nil {
				timer = time.NewTimer(150 * time.Millisecond)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(150 * time.Millisecond)
			}
			pending = timer.C
		case <-pending:
			batch := changes
			changes = make(map[string]struct{})
			pending = nil
			if !r.apply(batch) {
				r.rebuild()
			}
		}
	}
}

func (r *indexRoot) apply(changes map[string]struct{}) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.ready || r.closed {
		return true
	}
	if r.overflow {
		// 部分集合不能靠增量事件恢复完整性；重建后才能重新提供服务。
		return false
	}
	for native := range changes {
		canonical := r.canonical(native)
		r.remove(canonical)
		info, err := os.Lstat(native)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			if !r.addTree(native) {
				return false
			}
			continue
		}
		if info.Mode().IsRegular() {
			// 单文件事件也要守目录规则：watcher 常直接报文件路径（而非
			// 目录事件），若不加判，node_modules/隐藏目录里的新建文件会
			// 绕过 addTree 的 walkrules 检查直接进索引（2026-11-30 实测
			// node_modules/nm.txt 被搜到）。深度仍不在此判——深度上限
			// 相对搜索根，由查询侧负责。
			if rel, ok := r.relUnder(native); ok {
				segs := strings.Split(rel, "/")
				dir := r.path
				blocked := false
				for _, seg := range segs[:len(segs)-1] {
					dir = dir + "/" + seg
					if decision := r.rules.Dir(seg, 0, 0, false); decision.Skip {
						r.recordSkip(dir, decision)
						blocked = true
						break
					}
				}
				if blocked {
					continue
				}
			}
			r.addFile(canonical)
		}
	}
	r.service.revision.Add(1)
	// 本批次若刚越过文件数上限，立即重建；恢复或继续降级都不依赖下一条事件。
	return !r.overflow
}

func (r *indexRoot) addTree(native string) bool {
	if r.skippedPath(r.canonical(native)) {
		return true
	}
	// 入口目录自身的规模限制：增量路径的起点就是被改动的目录，没有父目录
	// 来判它（全量构建在父目录的 entry 上判，这里补上同一口径）。
	if native != r.native {
		children := 0
		if subs, err := os.ReadDir(native); err == nil {
			children = len(subs)
		}
		if decision := r.rules.Scale(0, children); decision.Skip {
			r.recordSkip(r.canonical(native), decision)
			return true
		}
	}
	ok := true
	err := filepath.WalkDir(native, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if walkErr := indexWalkError(name, r.native, entry, err); walkErr != nil {
				ok = false
				return walkErr
			}
			return nil
		}
		if entry.IsDir() {
			if name != native {
				// 与全量构建同一套规则（libs/walkrules）：隐藏/忽略目录与广度
				// 限制（子节点数超上限）一律跳过，并记账留痕。
				//
				// 增量路径以前用另一份硬编码名单（indexSkipDirs），与走查口径
				// 不一致：新建的 build/ 被误伤（搜不到、且不留痕），501 项的
				// 大目录不受规模限制（2026-11-30 实测）。
				//
				// 深度不在这里判：深度上限相对**搜索根**，查询侧按查询根判定。
				if decision := r.rules.Dir(entry.Name(), 0, 0, false); decision.Skip {
					r.recordSkip(r.canonical(name), decision)
					return fs.SkipDir
				}
				children := 0
				if subs, err := os.ReadDir(name); err == nil {
					children = len(subs)
				}
				if decision := r.rules.Scale(0, children); decision.Skip {
					r.recordSkip(r.canonical(name), decision)
					return fs.SkipDir
				}
			}
			if err := r.watcher.Add(name); err != nil {
				if errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist) {
					return fs.SkipDir
				}
				ok = false
				return err
			}
			return nil
		}
		if entry.Type().IsRegular() && entry.Type()&os.ModeSymlink == 0 {
			r.addFile(r.canonical(name))
		}
		return nil
	})
	return err == nil && ok
}

// recordSkip 记一条跳过（增量路径用），供搜索结果留痕。
// 同一路径同一原因只记一次：watcher 事件会反复触发（尤其单文件事件），
// 重复记账会让留痕计数虚高。
//
// 调用方（apply）已持有 r.mu：这里不能再取锁。
func (r *indexRoot) recordSkip(canonical string, decision walkrules.Decision) {
	for _, sk := range r.skipped {
		if sk.Path == canonical && sk.Reason == decision.Reason {
			return
		}
	}
	r.skipped = append(r.skipped, walkrules.Skip{
		Path:   canonical,
		Reason: decision.Reason,
		Detail: decision.Detail,
	})
}

func (r *indexRoot) addFile(canonical string) {
	if _, exists := r.files[canonical]; exists {
		return
	}
	if len(r.files) >= maxIndexedFiles {
		r.overflow = true
		return
	}
	r.files[canonical] = struct{}{}
}

func (r *indexRoot) remove(canonical string) {
	// 删除目录时需要移除其下所有文件：pathWithin(canonical, name) 为真表示
	// name 在 canonical 之下。
	for name := range r.files {
		if pathWithin(canonical, name) {
			delete(r.files, name)
		}
	}
}

var _ commands.FileIndex = (*Service)(nil)

// SkippedDirs 返回该根下因跳过规则而未收录的目录（供搜索结果留痕）。
//
// 它是 fsx 的可选探测接口（不改 vsh 的 commands.FileIndex 契约）：被跳过的
// 目录里的文件既不在索引里、也没被实时走查覆盖，用户得知道「那里没搜」。
func (s *Service) SkippedDirs(root string) []walkrules.Skip {
	if s == nil {
		return nil
	}
	target := path.Clean(root)
	root2 := s.findRoot(target)
	if root2 == nil {
		return nil
	}
	root2.mu.RLock()
	defer root2.mu.RUnlock()
	out := make([]walkrules.Skip, 0, len(root2.skipped))
	for _, skip := range root2.skipped {
		rel, ok := indexRelative(root2.path, skip.Path)
		if !ok {
			continue
		}
		if target != root2.path {
			relToTarget, ok := indexRelative(target, skip.Path)
			if !ok {
				continue
			}
			rel = relToTarget
		}
		out = append(out, walkrules.Skip{Path: rel, Reason: skip.Reason, Detail: skip.Detail})
	}
	return out
}
