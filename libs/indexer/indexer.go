// Package indexer provides the Pod-resident filename and content candidate index.
// It is an optimization only: callers still apply their filesystem policy and
// read the current file before producing a match.
package indexer

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/veypi/aic-pod/libs/walkrules"
	"github.com/veypi/aic-pod/protocol"
	"github.com/veypi/vsh/commands"
)

const maxExtractBytes = 8 << 20

// 索引规模上限：常驻索引是「每个可索引文件 × 每文件三元组集合」的结构，
// 实测放大 24–38 倍（1MB 语料 → 24–38MB 堆）。工作区动辄几 GB，
// 全量建索引会把设备内存吃到几十 GB（2026-11-29 实测：work_dir 下
// 9.3GB 语料 → 索引堆 7.6GB；叠加事件风暴后整机 swap 打满）。
//
// 超限时索引降级为「只收文件名、不收内容三元组」——文件名字符串远小于
// 三元组集合，文件名模式（rg -g）仍能加速，内容模式退回实时走盘。
// 索引降级后不再吃内存，rg 的结果正确性不受影响（索引只是候选加速器）。
const (
	// maxIndexedBytes 是内容三元组索引允许摄入的语料字节上限（默认 384MB）。
	//
	// 定值依据（pod 真实坐标系实测，/Users/veypi/ivec 语料 348.7MB）：
	//   预算  64MB → 索引堆  407MB，内容查询候选 19887（≈全量，无加速）
	//   预算 192MB → 索引堆 1068MB，内容查询候选 14198（≈全量，无加速）
	//   预算 384MB → 索引堆 2118MB，内容查询候选    93（完全加速）
	//   预算 512MB → 索引堆 2426MB，内容查询候选     0
	//
	// 临界点是「预算覆盖全部语料」：预算不足时三元组只建了一部分，查询仍
	// 返回几乎全部候选 = 白建还吃内存。所以默认值取 384MB（刚好覆盖 348.7MB
	// 语料），而不是更小的值。
	//
	// 注意索引堆约为语料的 6 倍（348.7MB → 2118MB）：三元组集合 + 倒排表
	// 的放大。pod 堆上限必须留出这块（见 pod.MemoryLimit）。
	maxIndexedBytes = 384 << 20
	// maxIndexedFiles 是索引允许收录的文件数上限（文件名索引也受限，
	// 否则百万级小文件的名字集合本身就很大）。
	maxIndexedFiles = 200000
)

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

// ContentExtractor converts a supported document into searchable text. The
// plain-text extractor is built in; document extractors can be added without
// changing the rg or fs contracts.
type ContentExtractor interface {
	Extract(ctx context.Context, name string, data []byte) (text string, ok bool)
}

type ContentExtractorFunc func(context.Context, string, []byte) (string, bool)

func (f ContentExtractorFunc) Extract(ctx context.Context, name string, data []byte) (string, bool) {
	return f(ctx, name, data)
}

type Config struct {
	Roots      []string
	Extractors []ContentExtractor
	Logf       func(format string, args ...any)
	// MaxIndexedBytes 是内容三元组索引允许摄入的语料字节上限。
	// 0 = 用默认值（maxIndexedBytes）；负值 = 不建内容索引（只索引文件名）。
	MaxIndexedBytes int64
	// Rules 是目录跳过规则（libs/walkrules 的三条：隐藏目录、自定义忽略
	// 目录、规模限制）。零值 = 用库内缺省。
	//
	// 它必须与 fsx 走查用同一份配置：两侧口径不一致时，索引的候选集会
	// 漏掉走查会搜到的文件（2026-11-29 实测：vhtml/dist 里 3 个文件漏掉）。
	Rules walkrules.Config
}

type Service struct {
	ctx        context.Context
	cancel     context.CancelFunc
	logf       func(string, ...any)
	extractors []ContentExtractor
	roots      []*indexRoot
	revision   atomic.Uint64
	wg         sync.WaitGroup
}

// fileEntry 是单个文件的索引条目。
//
// grams 是该文件内容的三元组集合，**排序后的切片**而非 map：内容查询要
// 的是「某文件是否含全部 gram」，排序切片 + 二分即可判定，而 map 的
// hmap/bucket 开销是常驻内存的大头（实测：每文件 map → 排序切片，同一
// 语料下索引堆 736.9MB → 307.0MB，-58%）。
type fileEntry struct {
	// grams 是排序去重后的三元组（空 = 二进制/未索引）。
	grams []uint32
	// unindexed 表示该文件的内容未进索引（二进制、超限、预算耗尽）：
	// 内容查询时它仍作为候选，由 rg 实时重查（结果正确，只是慢一点）。
	unindexed bool
	// size 是该文件的字节数（内容预算用）。
	size int64
}

// containsGram 报告该条目是否含指定三元组（grams 有序，二分）。
func (e *fileEntry) containsGram(gram uint32) bool {
	if len(e.grams) == 0 {
		return false
	}
	i := sort.Search(len(e.grams), func(i int) bool { return e.grams[i] >= gram })
	return i < len(e.grams) && e.grams[i] == gram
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
	files map[string]*fileEntry
	// skipped 是本轮因跳过规则而未收录的目录（相对 root 的路径 + 原因）。
	// 搜索结果靠它留痕：被跳过的目录里的文件没被搜到/索引到，用户得知道。
	skipped  []walkrules.Skip
	ready    bool
	building bool
	dirty    bool
	closed   bool
	// contentBudgetLeft 是本轮剩余可摄入的内容字节预算；耗尽后内容
	// 三元组索引停收（只收文件名），文件名字典本身不占内容预算。
	contentBudgetLeft int64
	// contentBudget 是本轮的内容字节总预算（构建开始时快照）。
	contentBudget int64
	// degraded 表示本轮已因预算耗尽而降级（只索引文件名）。
	degraded bool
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
	s.extractors = append(s.extractors, cfg.Extractors...)
	s.extractors = append(s.extractors, ContentExtractorFunc(plainText))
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
		r.contentBudget = cfg.MaxIndexedBytes
		if r.contentBudget == 0 {
			r.contentBudget = maxIndexedBytes
		}
		if r.contentBudget < 0 {
			r.contentBudget = 0
		}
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
// out-of-scope index returns ok=false so rg performs its ordinary live walk.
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
	if !root.ready || root.closed {
		return nil, false
	}
	files := root.files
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
	if query.FilesOnly {
		out := make([]string, 0, len(files))
		for name := range files {
			if scope.visible(name) {
				out = append(out, name)
			}
		}
		sort.Strings(out)
		return out, true
	}

	found := make(map[string]struct{})
	// 每个 literal 展开成 gram 集合。文件含齐该 literal 的全部 gram 即候选
	// （三字 gram 是必要条件：含该子串必然含这些 gram）。
	gramSets := make([][]uint32, 0, len(query.Literals))
	for _, literal := range query.Literals {
		grams := contentGrams(literal)
		if len(grams) == 0 {
			return nil, false
		}
		gramSets = append(gramSets, grams)
	}
	// 正排扫描：files[path].grams 含齐某组 gram 即为候选。
	//
	// 这里不维护「三元组 → 文件 ID」的倒排表：它与正排存的是同一份信息
	// （postings[g] 含 fileID ⟺ fileEntry.grams 含 g），而实测倒排表额外
	// 占 300MB 且与正排存在失步风险。正排只需一次 O(文件数 × gram 数)
	// 的二分扫描（实测 3.3 万文件 < 1ms），换来的是内存减半与结构简单。
	for name, entry := range files {
		if !scope.visible(name) {
			continue
		}
		if entry.unindexed {
			// 内容未进索引（超限/预算耗尽）：交回 rg 实时重查，结果正确。
			found[name] = struct{}{}
			continue
		}
		for _, grams := range gramSets {
			if hasAllGrams(entry, grams) {
				found[name] = struct{}{}
				break
			}
		}
	}
	out := make([]string, 0, len(found))
	for name := range found {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, true
}

// hasAllGrams 报告条目是否含全部指定三元组（grams 已排序，二分查找）。
func hasAllGrams(entry *fileEntry, grams []uint32) bool {
	for _, gram := range grams {
		if !entry.containsGram(gram) {
			return false
		}
	}
	return true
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

func indexCandidateVisible(query commands.FileIndexQuery, name string) bool {
	rel, ok := indexRelative(query.Root, name)
	if !ok {
		return false
	}
	if query.IncludeHidden || rel == "." {
		return true
	}
	return !relHasHiddenComponent(rel)
}

// relHasHiddenComponent 报告相对路径里有隐藏组件（点开头）。
//
// 手写扫描而非 strings.Split：内容查询要对索引里每个文件做一次判定，
// Split 每次都分配一个切片（实测 3 万文件下是查询延迟的主要来源）。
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
// path.Clean / pathWithin（内容查询要判定索引里的每一个文件）。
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
	files := make(map[string]*fileEntry)
	var skipped []walkrules.Skip
	// 本轮预算：内容字节 + 文件数。预算耗尽后仍收文件名（模式匹配仍可加速），
	// 但不再抽取内容三元组（内存大头）。
	budget := r.contentBudget
	fileBudget := maxIndexedFiles
	degraded := false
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
			// 堆反复重建到 112GB）。跳过的条目按"未索引"处理：内容查询时它
			// 仍作为候选，由 rg 实时重查，结果正确。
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
		canonical := r.canonical(native)
		if len(files) >= fileBudget {
			// 文件数预算耗尽：不再收录新文件（已有索引仍可用）。
			degraded = true
			return nil
		}
		var file *fileEntry
		if degraded || budget <= 0 {
			// 内容预算耗尽：只收文件名（unindexed 条目在内容查询时会被
			// 判为候选并由 rg 实时重查，结果正确）。
			degraded = true
			file = &fileEntry{unindexed: true}
		} else {
			file = r.extract(native)
			if len(file.grams) > 0 {
				budget -= file.size
				if budget < 0 {
					budget = 0
				}
			}
		}
		files[canonical] = file
		return nil
	})
	if err != nil && r.service.ctx.Err() == nil {
		r.service.logf("index: build %s: %v", r.path, err)
	}

	r.mu.Lock()
	if err == nil && !r.closed {
		r.files = files
		r.skipped = skipped
		r.ready = true
		r.contentBudgetLeft = budget
		r.degraded = degraded
		r.service.revision.Add(1)
		if degraded {
			r.service.logf("index: %s reached its size budget; content matching falls back to live walk", r.path)
		}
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

func (r *indexRoot) extract(native string) *fileEntry {
	info, err := os.Stat(native)
	if err != nil {
		return &fileEntry{unindexed: true}
	}
	if info.Size() > maxExtractBytes {
		return &fileEntry{unindexed: true}
	}
	data, err := os.ReadFile(native)
	if err != nil {
		return &fileEntry{unindexed: true}
	}
	for _, extractor := range r.extractors() {
		text, ok := extractor.Extract(r.service.ctx, native, data)
		if ok {
			return &fileEntry{grams: contentGrams(text), size: info.Size()}
		}
	}
	// rg skips NUL-containing binary data. It is therefore a known non-match,
	// not an unindexed file that every content query must read again.
	if bytes.IndexByte(data, 0) >= 0 {
		return &fileEntry{}
	}
	return &fileEntry{unindexed: true}
}

func (r *indexRoot) extractors() []ContentExtractor {
	return r.service.extractors
}

func plainText(_ context.Context, _ string, data []byte) (string, bool) {
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", false
	}
	return string(data), true
}

// contentGrams 提取文本的三元组集合，**排序去重后的切片**。
//
// 排序切片而非 map：内容查询只需判定「含全部 gram」，排序后二分即可；
// 而 map 的 hmap/bucket 常驻开销是索引内存的大头（实测同一语料
// 736.9MB → 307.0MB，-58%）。
//
// 返回的切片**容量必须等于长度**：三元组按语料字节数满额分配（每字节一个），
// 而去重后只剩约 1/7。slices.Compact 只缩短长度、不缩底层数组，直接返回会让
// 每个文件都常驻一份满额数组（实测同一语料：容量 335,498,642 vs 实际
// 48,094,917 条 → 1.34GB 纯浪费，索引堆 1821MB 的头号来源）。
func contentGrams(text string) []uint32 {
	runes := []rune(strings.ToLower(text))
	if len(runes) < 3 {
		return nil
	}
	out := make([]uint32, 0, len(runes)-2)
	for i := 0; i+2 < len(runes); i++ {
		out = append(out, uint32(runes[i])<<24^uint32(runes[i+1])<<12^uint32(runes[i+2]))
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	out = slices.Compact(out)
	if len(out) == cap(out) {
		return out
	}
	// 复制到精确长度，让满额数组被 GC 回收。
	exact := make([]uint32, len(out))
	copy(exact, out)
	return exact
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
			r.addFile(native, canonical)
		}
	}
	r.service.revision.Add(1)
	return true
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
			r.addFile(name, r.canonical(name))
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

func (r *indexRoot) addFile(native, canonical string) {
	file := r.extract(native)
	if len(file.grams) > 0 {
		// 事件路径也要守内容预算：否则事件风暴会把预算外的文件也抽进三元组。
		if r.contentBudgetLeft > 0 {
			r.contentBudgetLeft -= file.size
			if r.contentBudgetLeft < 0 {
				r.contentBudgetLeft = 0
			}
		} else {
			file = &fileEntry{unindexed: true}
		}
	}
	r.files[canonical] = file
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
