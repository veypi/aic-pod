package fsx

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/veypi/aic-pod/libs/walkrules"
)

// fsRg 实现 rg（§4.6）：内容搜索与文件列举。JSON 参数：
//
//	{pattern, path?, glob?, all?, limit?, context?}  内容搜索
//	{path?, glob?, all?, limit?}                     pattern 缺省 = 递归列出文件
//
// 输出为结构化 JSON（与 web_search/ls 一致，前端免解析）：
//   - 内容搜索 {"files":[{"path":P,"matches":[{"line":N,"text":T}|{"line":N,"text":T,"ctx":true}]}],
//     "note"?}——ctx 行 = context 上下文行（GNU grep -C 惯例：上下文区相邻或
//     重叠时合并，无未选行不打分隔；结构化后无 -- 分隔符，行序即上下文序）；
//     note 仅在跳过 minified 文件时出现（"N minified files skipped, use all=true to include"）；
//   - 列举模式（pattern 缺省）{"files":[P1,P2,...]}；
//   - 无匹配/无文件恒为 {"files":[]}（+可选 note）。
// 行尾 \r 剥除；同文件命中按行号升序排列。
//
// smart case（ripgrep 惯例）：pattern 不含大写字母 → 大小写不敏感；
// 含大写 → 敏感。词边界直接在 pattern 里写 \b。
//
// 对齐真实 rg：默认跳过隐藏文件与隐藏目录（点开头），all 收录；
// 平台行为（文档明示）：全局输出行数上限（默认 50，limit 可调至 200；
// 命中与上下文行同池计数）+ truncated 标记、128KB 输出预算、skipDirs
// 与点目录跳过、二进制文件跳过。
// glob 按文件名匹配（basename，* 任意序列 / ? 单字符，完整匹配），
// 多 include glob 为 OR；! 前缀 = 排除 glob；不支持 ** 跨目录。

// rgUnsupportedPatterns 是 Rust regex 同族不支持的特性清单（lookaround/backreference），
// 与 JS 端校验清单一致：命中即显式报错并引导 shell 逃生舱。
var rgUnsupportedPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\(\?<?[=!]`), // (?= (?! (?<= (?<!
	regexp.MustCompile(`\\[1-9]`),    // \1..\9 backreference
}

const rgUnsupportedHint = `pattern is not supported on this environment (restricted: no lookaround/backreference), use bash -c "grep -P ..." on a physical host`

// rgDefaultLimit 是默认全局输出行数平台上限（命中+上下文行同池）。
const rgDefaultLimit = 50

// rgMaxLimit 是 limit 参数上限（防上下文放大撑爆预算：200 行 × 单行 4KB
// 上限的理论极值仍受 128KB 字节预算收敛）。
const rgMaxLimit = 200

// rgMaxContext 是 context 参数上限（等价 grep -C 的 N）。
const rgMaxContext = 10

// 重活观测阈值：扫描文件数或耗时超限即记一行日志。pod 日志原先不含 exec/fs
// 内容，高 CPU 事故无法定位到具体调用（2026-12-08 桌面端 911% 事故）。
const (
	rgHeavyScanFiles    = 2000
	rgHeavyScanDuration = 5 * time.Second
)

// clampInt 把 v 钳制到 [lo, hi]。
func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// clampNote 把钳制事实写进结果 attrs：仅请求值越界时写入实际生效值，
// 模型据此知道参数被收窄（无钳制则不出现该键）。
func clampNote(r *Result, key string, requested *int, applied int) {
	if r == nil || requested == nil || *requested == applied {
		return
	}
	r.set(key, applied)
}

// rgMaxLineBytes 是匹配行内容的单行字节上限（§2.5：minified/单行超长文件
// 命中时防止单行输出撑爆总预算；超限 rune 安全截断并追加标记）。
const rgMaxLineBytes = 4 << 10 // 4KB

// clipRgText 按字节截断超长匹配行内容（rune 边界收刀），超限追加标记。
func clipRgText(text string) string {
	if len(text) <= rgMaxLineBytes {
		return text
	}
	cut := rgMaxLineBytes
	for cut > 0 && !utf8.ValidString(text[:cut]) {
		cut--
	}
	return text[:cut] + "...[truncated]"
}

// minified 判定（§4.6）：三级判定。①命名约定快路径：*.min.js/*.min.css/*.min.mjs
// 后缀即压缩语义（零 I/O，构建工具通用输出名）；②采样快路径：文件 ≥
// minifiedMinBytes 且采样前 minifiedHeadBytes 内换行数 < minifiedMinLines 即判定为
// 压缩/单行文件（minified bundle、vendored 压缩库、单行 JSON）——命中行对 AI
// 无意义（4KB 截断后仍是乱码），默认跳过（all 收录，显式单文件路径不跳过）；
// ③可疑区间兜底：头部含长 license 注释等使采样内换行 ≥ 32 的压缩库（如
// echarts.min.js：1MB/45 行，前 64KB 内 35 个换行）且采样换行 <
// minifiedSuspectLines 时，改用全文件平均行长判定——size/行数 >
// minifiedAvgLineBytes 仍判 minified。采样换行 ≥ minifiedSuspectLines 必为正常
// 格式化文件（真实代码分布：正常文件 64KB 采样换行 ≥ 1250，压缩文件 ≤ 34），
// 直接非 minified，不做全文件统计（避免正常文件多一遍全读）。
const (
	minifiedHeadBytes    = 64 << 10
	minifiedMinLines     = 32
	minifiedMinBytes     = 32 << 10
	minifiedSuspectLines = 256     // 可疑区间上界：≥ 此值必为正常文件
	minifiedAvgLineBytes = 1 << 10 // 1KB/行：正常格式化代码平均行长远低于此
)

// minifiedNameSuffixes 是压缩产物命名约定后缀（构建工具通用输出名）。
var minifiedNameSuffixes = []string{".min.js", ".min.css", ".min.mjs"}

// isMinifiedName 按命名约定判定压缩产物（后缀匹配，不依赖路径分隔符——
// Windows 盘符路径同样命中）。
func isMinifiedName(p string) bool {
	for _, s := range minifiedNameSuffixes {
		if strings.HasSuffix(p, s) {
			return true
		}
	}
	return false
}

// isMinified 判定文件是否为 minified/单行超长：三级判定（§4.6）。
// ①命名约定（*.min.js 等，零 I/O）；②采样快路径：前 minifiedHeadBytes 字节内
// 换行 < minifiedMinLines；③可疑区间兜底（采样换行 < minifiedSuspectLines 时）：
// 全文件平均行长（size/行数）> minifiedAvgLineBytes。采样换行 ≥ 可疑区间上界
// 直接非 minified（正常文件，不做全文件统计）。
// 读失败/空文件/小文件按非 minified 处理（后续扫描分支会报真正的错误）。
func isMinified(env *Env, p string) bool {
	if isMinifiedName(p) {
		return true
	}
	info, err := env.FS.Stat(p)
	if err != nil || info.Size() < minifiedMinBytes {
		return false
	}
	size := info.Size()
	n := size
	if n > minifiedHeadBytes {
		n = minifiedHeadBytes
	}
	f, err := env.FS.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, n)
	if _, err := io.ReadFull(f, buf); err != nil && err != io.EOF {
		return false
	}
	sampleNL := bytes.Count(buf, []byte{'\n'})
	if sampleNL < minifiedMinLines {
		return true
	}
	if sampleNL >= minifiedSuspectLines {
		return false // 正常格式化文件，跳过全文件统计
	}
	// 可疑区间（头部含长 license 注释的压缩库等）：全文件平均行长兜底
	// （行数 = \n 计数，与 JS 端 indexOf 一致）
	var lines int64
	if size <= streamThreshold {
		data, err := env.FS.ReadFile(p)
		if err != nil {
			return false
		}
		lines = int64(bytes.Count(data, []byte{'\n'}))
	} else {
		lines = int64(sampleNL)             // 采样段计数
		r := bufio.NewReaderSize(f, 64<<10) // 从采样偏移续扫
		for {
			line, err := r.ReadString('\n')
			if len(line) > 0 {
				lines++
			}
			if err != nil {
				break
			}
		}
	}
	return lines > 0 && size/lines > minifiedAvgLineBytes
}

// checkRgVirtualRoot 拒绝从虚拟挂载根（windows 盘符列表根）发起的 rg：
// 递归遍历全部盘符无界（rgWalk 无节点上限），必须指定盘符路径。
func checkRgVirtualRoot(env *Env, abs string) error {
	if env.VirtualRoot && abs == "/" {
		return fsErr("rg", `path "/" is a virtual drive list on this host; specify a drive path (e.g. C:/)`)
	}
	return nil
}

func fsRg(ctx context.Context, env *Env, p *fsParams) (*Result, error) {
	// glob：! 前缀 = 排除 glob（合法）；** 仍受限（跨目录语义不实现）
	for _, g := range p.Glob {
		if body := strings.TrimPrefix(g, "!"); strings.Contains(body, "**") {
			return nil, fsErr("rg", "glob %q is not supported on this environment (restricted: no '**')", g)
		}
	}
	// limit：全局输出行数上限（命中+上下文行同池；默认 50，上限 200）。
	// 越界钳制执行而非报错（2026-10-10）：模型多要几行不值得浪费一个回合；
	// 实际生效值仅在钳制发生时回显在结果 attrs（clampNote）。
	limit := rgDefaultLimit
	if p.Limit != nil {
		limit = clampInt(*p.Limit, 1, rgMaxLimit)
	}
	// context：命中行上下各 N 行（默认 0，上限 10）。同样越界钳制。
	rgCtx := 0
	if p.Context != nil {
		rgCtx = clampInt(*p.Context, 0, rgMaxContext)
	}

	target := env.Workdir
	if p.Path != "" {
		target = p.Path
	}

	// 递归走查闸门（拒绝过宽的根 / 并发名额）——内容搜索与文件列举共用。
	walkAbs, err := env.Resolve(target)
	if err != nil {
		return nil, fsOpErr("rg", err)
	}
	release, err := env.acquireWalk(ctx, walkAbs)
	if err != nil {
		return nil, err
	}
	defer release()

	// pattern 缺省 = 列举模式：纯文件列举（字节序，limit 上限）
	if p.Pattern == "" {
		if rgCtx > 0 {
			return nil, fsErr("rg", "context is only valid for content search (pattern is required)")
		}
		res, err := rgFiles(ctx, env, target, p.Glob, p.All, limit, p.Depth)
		clampNote(res, "limit", p.Limit, limit)
		return res, err
	}
	for _, re := range rgUnsupportedPatterns {
		if re.MatchString(p.Pattern) {
			return nil, fsErr("rg", "%s", rgUnsupportedHint)
		}
	}
	// smart case：pattern 不含大写字母 → 大小写不敏感（ripgrep --smart-case 惯例）
	pattern := p.Pattern
	if !hasUpper(pattern) {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fsErr("rg", "invalid pattern: %s", err)
	}

	abs, err := env.Resolve(target)
	if err != nil {
		return nil, fsOpErr("rg", err)
	}
	if err := checkRgVirtualRoot(env, abs); err != nil {
		return nil, err
	}
	if err := env.CheckPolicy("fs rg", abs, false); err != nil {
		return nil, err
	}
	info, err := env.FS.Stat(abs)
	if err != nil {
		return nil, fsOpErr("rg", err)
	}
	// 单文件直搜（显式路径不受 glob 过滤，也不做 minified 跳过）；目录搜索
	// 边遍历边扫描，达到输出限制立即停止，不再预先收集完整候选文件集。
	var files rgFileIter
	var skips []walkrules.Skip
	includeMinified := p.All
	if !info.IsDir() {
		files = func(yield func(string) bool) error {
			yield(abs)
			return nil
		}
		includeMinified = true
	} else if indexed, ok := rgIndexedContent(ctx, env, abs, p.Pattern, p.Glob, p.All, nil, &skips); ok {
		files = indexed
		// 索引侧的跳过记录（若索引暴露）：同一套规则在索引构建时也生效，
		// 被跳过的目录对索引不可见 → 搜索结果同样不覆盖那里，必须留痕。
		skips = append(skips, indexSkippedDirs(env, abs)...)
	} else {
		files = func(yield func(string) bool) error {
			return rgWalkDepthRules(ctx, env, abs, p.Glob, p.All, yield, 0, 0, env.walkRules(), &skips)
		}
	}
	scanned := 0
	inner := files
	files = func(yield func(string) bool) error {
		return inner(func(f string) bool {
			scanned++
			return yield(f)
		})
	}
	started := time.Now()
	res, err := rgSearch(ctx, env, abs, files, re, limit, rgCtx, includeMinified, &skips)
	if env.Logf != nil && (scanned >= rgHeavyScanFiles || time.Since(started) >= rgHeavyScanDuration) {
		env.Logf("fs rg: scanned %d files in %s (path=%s)", scanned, time.Since(started).Round(time.Millisecond), abs)
	}
	clampNote(res, "limit", p.Limit, limit)
	clampNote(res, "context", p.Context, rgCtx)
	return res, err
}

// hasUpper 报告 pattern 是否含大写字母（smart case 判定）。
func hasUpper(s string) bool {
	for _, r := range s {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// rgFileIter 按需产出文件；yield 返回 false 时以 errRgStop 提前结束遍历。
type rgFileIter func(yield func(path string) bool) error

var errRgStop = errors.New("rg iteration stopped")

// rgWalkDepth 递归遍历目录下的文件（对齐真实 rg：默认跳过隐藏文件与隐藏目录，
// --hidden 收录；skipDirs 恒跳过；glob 按文件名过滤）。depth 为递归深度（入口传 0）。
//
// 三条跳过规则（libs/walkrules，与设备端常驻索引同口径）：
//  1. 隐藏目录（名字以 "." 开头，--hidden 除外）
//  2. 自定义忽略目录（node_modules/vendor/…，可配）
//  3. 规模限制（子节点数 / 递归深度超上限）
//
// 被跳过的目录记入 skips（返回值），由调用方写进结果 note —— 用户得知道
// 「这里没搜」，否则搜索结果看起来像「没有匹配」。
func rgWalkDepth(ctx context.Context, env *Env, dir string, globs []string, hidden bool, fn func(path string) bool, depth int) error {
	return rgWalkDepthRules(ctx, env, dir, globs, hidden, fn, depth, 0, env.walkRules(), nil)
}

// rgWalkDepthRules 是带规则与跳过记录收集的遍历实现。
//
// depth 是**剩余深度预算**（fs rg 的 depth 参数，递减）；level 是**距根层数**
// （根为 0，向下递增）——两者含义不同，不能混用。
func rgWalkDepthRules(ctx context.Context, env *Env, dir string, globs []string, hidden bool, fn func(path string) bool, depth, level int, rules walkrules.Config, skips *[]walkrules.Skip) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := env.FS.ReadDir(dir)
	if err != nil {
		// Recursive search treats an unreadable directory like native rg's
		// non-fatal traversal error: skip it and keep searching siblings.
		// The explicit root is still statted and rejected by the caller.
		if errors.Is(err, fs.ErrPermission) {
			return nil
		}
		return err
	}
	// 规则 3 的规模限制：目录自己的条目数超上限、或所在层数超上限 → 整个
	// 目录不进入。判定放在这里（条目已读出），而不是在父目录里猜子目录的
	// 大小。根目录（level 0）不受限——它就是用户显式指定的搜索范围。
	if level > 0 {
		if decision := rules.Scale(level, len(entries)); decision.Skip {
			if skips != nil {
				*skips = append(*skips, walkrules.Skip{
					Path:   dir,
					Reason: decision.Reason,
					Detail: decision.Detail,
				})
			}
			return nil
		}
	}
	for _, e := range entries {
		name := e.Name()
		hiddenName := strings.HasPrefix(name, ".")
		if e.IsDir() {
			decision := rules.Dir(name, level+1, 0, hidden)
			if decision.Skip {
				if skips != nil {
					*skips = append(*skips, walkrules.Skip{
						Path:   joinSub(dir, name),
						Reason: decision.Reason,
						Detail: decision.Detail,
					})
				}
				continue
			}
			if depth == 1 {
				continue
			}
			next := depth
			if next > 0 {
				next--
			}
			if err := rgWalkDepthRules(ctx, env, joinSub(dir, name), globs, hidden, fn, next, level+1, rules, skips); err != nil {
				return err
			}
			continue
		}
		if hiddenName && !hidden {
			continue
		}
		if globOK(globs, name) && !fn(joinSub(dir, name)) {
			return errRgStop
		}
	}
	return nil
}

// globMatch 是 rg 文件名 glob（自 vcore argv.go 移植：* 任意序列、? 单字符，
// 完整匹配）。线性双指针：O(len(s)) 时间、O(1) 额外空间。
func globMatch(pattern, s string) bool {
	p, t := []rune(pattern), []rune(s)
	i, j := 0, 0
	star, mark := -1, 0
	for i < len(t) {
		switch {
		case j < len(p) && (p[j] == '?' || p[j] == t[i]):
			i++
			j++
		case j < len(p) && p[j] == '*':
			star, mark = j, i
			j++
		case star >= 0:
			mark++
			i = mark
			j = star + 1
		default:
			return false
		}
	}
	for j < len(p) && p[j] == '*' {
		j++
	}
	return j == len(p)
}

// globOK：include glob OR 任一命中即通过；! 前缀 = 排除 glob（命中任一
// 排除即不通过）；无 include = 全通过。** 在 fsRg 入口已拒绝。
func globOK(globs []string, name string) bool {
	var inc []string
	for _, g := range globs {
		if strings.HasPrefix(g, "!") {
			if globMatch(strings.TrimPrefix(g, "!"), name) {
				return false
			}
			continue
		}
		inc = append(inc, g)
	}
	if len(inc) == 0 {
		return true
	}
	for _, g := range inc {
		if globMatch(g, name) {
			return true
		}
	}
	return false
}

// rgFiles 实现 --files：边遍历边输出，达到行数或字节预算立即停止。
func rgFiles(ctx context.Context, env *Env, target string, globs []string, hidden bool, limit int, depths ...*int) (*Result, error) {
	depth := 0
	if len(depths) > 0 && depths[0] != nil {
		depth = *depths[0]
		if depth < 0 {
			return nil, fsErr("rg", "depth must be nonnegative")
		}
	}
	abs, err := env.Resolve(target)
	if err != nil {
		return nil, fsOpErr("rg", err)
	}
	if err := checkRgVirtualRoot(env, abs); err != nil {
		return nil, err
	}
	if err := env.CheckPolicy("fs rg", abs, false); err != nil {
		return nil, err
	}
	info, err := env.FS.Stat(abs)
	if err != nil {
		return nil, fsOpErr("rg", err)
	}
	r := newResult()
	jb := newRGJSONBuf(rgNoteMax) // 预留尾部闭合 + 可选 note（见 rgNoteMax）
	jb.write(`{"files":[`)
	rows := 0
	truncated := false
	var skips []walkrules.Skip
	yield := func(f string) bool {
		fj, err := json.Marshal(f)
		if err != nil {
			return true
		}
		s := string(fj)
		if rows > 0 {
			s = "," + s // 逗号与元素原子写入，防悬空逗号
		}
		if !jb.write(s) {
			truncated = true
			return false
		}
		rows++
		if rows >= limit {
			return false
		}
		return true
	}
	if !info.IsDir() {
		// 单文件显式路径：直出（不受隐藏/glob 过滤，对齐真实 rg 显式路径语义）
		yield(abs)
	} else {
		files := rgFileIter(func(yield func(string) bool) error {
			return rgWalkDepthRules(ctx, env, abs, globs, hidden, yield, depth, 0, env.walkRules(), &skips)
		})
		if indexed, ok := rgIndexedFiles(ctx, env, abs, globs, hidden, depth, &skips); ok {
			files = indexed
			skips = append(skips, indexSkippedDirs(env, abs)...)
		}
		if err := files(yield); err != nil {
			if !errors.Is(err, errRgStop) {
				return nil, fsOpErr("rg", err)
			}
			truncated = true
		}
	}
	if len(skips) > 0 {
		// 列举模式也要留痕：被跳过的目录里的文件没被列出。
		jb.close(fmt.Sprintf(rgNoteFmt, walkrules.Note(skips)))
	} else {
		jb.close(`]}`)
	}
	r.Content = jb.done()
	if truncated {
		r.set("truncated", true)
	}
	return r, nil
}

// rgNoteMax 是 note 尾部的最坏情况长度（两个计数都是 int64 最大值 + 目录
// 原因分布），用于 rgSearch 的 rgJSONBuf 预留收尾空间。
const rgNoteMax = `],"note":"9223372036854775807 directories skipped (hidden:9223372036854775807, ignore-dir:9223372036854775807, breadth:9223372036854775807, depth:9223372036854775807); 9223372036854775807 minified files skipped, use all=true to include"}`

// rgNoteFmt 是实际 note 尾部模板（目录原因分布已由 walkrules.Note 拼好）。
const rgNoteFmt = `],"note":"%s"}`

// rgJSONBuf 是 rg JSON 输出的预算感知增量构建器：构建时预留尾部闭合
// （含可选 note）空间，内容写满即截断（write 返回 false）但 close 恒成功——
// 输出恒为合法 JSON 且总字节 ≤ MaxContentBytes。
type rgJSONBuf struct {
	b         strings.Builder
	tail      string
	limit     int
	truncated bool
}

func newRGJSONBuf(tail string) *rgJSONBuf {
	return &rgJSONBuf{tail: tail, limit: MaxContentBytes - len(tail)}
}

// write 追加内容；超预算返回 false 并置 truncated（此后 write 全部拒绝）。
func (j *rgJSONBuf) write(s string) bool {
	if j.truncated || j.b.Len()+len(s) > j.limit {
		j.truncated = true
		return false
	}
	j.b.WriteString(s)
	return true
}

// close 强制写入收尾（调用方保证 end 长度 ≤ 构造时预留的 tail）。
func (j *rgJSONBuf) close(end string) {
	j.b.WriteString(end)
}

func (j *rgJSONBuf) done() string {
	return j.b.String()
}

// rgRow 是单文件扫描的一条输出行（sep = 组间 -- 分隔行）。
type rgRow struct {
	sep   bool
	line  int
	text  string
	match bool
}

// rgEmit 单遍扫描+上下文展开（GNU grep -C 语义）：
//   - 命中行前 rgCtx 行经 pending 缓冲补发、后 rgCtx 行由 after 计数直发；
//   - 上下文区相邻或重叠（两命中之间无未选行）合并为一个组，组间插入 --；
//   - 内容行数（不含 --）达到 maxRows 后进入探测模式：继续扫描但不收集，
//     后续仍有命中才标记 truncated（文件恰好耗尽则不误标）。
func rgEmit(next func() (int, string, bool), re *regexp.Regexp, rgCtx, maxRows int) (rows []rgRow, truncated bool) {
	var pending []rgRow // before-context 缓冲（至多 rgCtx 行）
	lastEmitted := 0    // 最近已输出内容行号（0 = 组未开）
	after := 0
	n := 0
	for {
		num, text, ok := next()
		if !ok {
			break
		}
		isMatch := re.MatchString(text)
		if n >= maxRows {
			// 预算已满：只探测剩余行是否还有命中（决定 truncated）
			if isMatch {
				truncated = true
				break
			}
			continue
		}
		if isMatch {
			// 组间断判定：新命中（或其 before 缓冲首行）与上一输出行不衔接 → --
			start := num
			if len(pending) > 0 {
				start = pending[0].line
			}
			if rgCtx > 0 && lastEmitted > 0 && start != lastEmitted+1 {
				rows = append(rows, rgRow{sep: true})
			}
			for _, pr := range pending {
				if n >= maxRows {
					truncated = true
					break
				}
				rows = append(rows, pr)
				n++
				lastEmitted = pr.line
			}
			pending = nil
			if n >= maxRows {
				// 命中行自身放不下：截断（存在被压制的命中）
				truncated = true
				break
			}
			rows = append(rows, rgRow{line: num, text: text, match: true})
			n++
			lastEmitted = num
			after = rgCtx
			continue
		}
		if after > 0 {
			rows = append(rows, rgRow{line: num, text: text})
			n++
			lastEmitted = num
			after--
		} else if rgCtx > 0 {
			pending = append(pending, rgRow{line: num, text: text})
			if len(pending) > rgCtx {
				pending = pending[1:]
			}
		}
	}
	return rows, truncated
}

// rgSearch 实现内容搜索：文件按需到达，逐文件扫描+上下文展开，全局 limit 截断。
// includeMinified=false 时 minified 文件（isMinified）跳过并写入正文 note
// （all=true 收录；显式单文件路径恒 includeMinified=true）。
func rgSearch(ctx context.Context, env *Env, abs string, files rgFileIter, re *regexp.Regexp, limit, rgCtx int, includeMinified bool, skips *[]walkrules.Skip) (*Result, error) {
	r := newResult()
	// 预留最大 note 空间：内容写满即截断，收尾（数组闭合+可选 note）恒可写
	jb := newRGJSONBuf(rgNoteMax)
	jb.write(`{"files":[`)
	contentRows := 0
	truncated := false
	clipped := false
	skipped := 0
	firstFile := true
	var cancelErr error
	walkErr := files(func(f string) bool {
		if err := ctx.Err(); err != nil {
			cancelErr = err
			return false
		}
		if contentRows >= limit {
			truncated = true
			return false
		}
		if !includeMinified && isMinified(env, f) {
			skipped++
			return true
		}
		frows, ftrunc, err := rgFileRows(env, f, re, rgCtx, limit-contentRows)
		if err != nil || len(frows) == 0 {
			return true // 读不了的文件/二进制文件跳过
		}
		if ftrunc {
			truncated = true
		}
		// 文件级原子 chunk：逗号+整文件整体写入预算检查，超限丢弃（JSON 恒闭合）
		var fb strings.Builder
		fb.WriteString(`{"path":`)
		pj, err := json.Marshal(f)
		if err != nil {
			return true
		}
		fb.Write(pj)
		fb.WriteString(`,"matches":[`)
		fRows := 0
		firstRow := true
		for _, r := range frows {
			if r.sep {
				continue // 结构化后组间分隔无意义（行序即上下文序）
			}
			text := r.text
			if len(text) > rgMaxLineBytes {
				text = clipRgText(text)
				clipped = true
			}
			tj, err := json.Marshal(text)
			if err != nil {
				continue
			}
			if !firstRow {
				fb.WriteString(",")
			}
			firstRow = false
			fb.WriteString(`{"line":`)
			fb.WriteString(strconv.Itoa(r.line))
			fb.WriteString(`,"text":`)
			fb.Write(tj)
			if !r.match {
				fb.WriteString(`,"ctx":true`)
			}
			fb.WriteString(`}`)
			fRows++
		}
		if fRows == 0 {
			return true
		}
		chunk := fb.String() + `]}`
		if !firstFile {
			chunk = "," + chunk
		}
		if !jb.write(chunk) {
			truncated = true
			return false
		}
		firstFile = false
		contentRows += fRows
		if contentRows >= limit {
			return false
		}
		return true
	})
	if cancelErr != nil {
		return nil, fsOpErr("rg", cancelErr)
	}
	if walkErr != nil {
		if !errors.Is(walkErr, errRgStop) {
			return nil, fsOpErr("rg", walkErr)
		}
		truncated = true
	}
	if skipped > 0 {
		minifiedNote := fmt.Sprintf("%d minified files skipped, use all=true to include", skipped)
		if skips != nil && len(*skips) > 0 {
			jb.close(fmt.Sprintf(rgNoteFmt, walkrules.Note(*skips)+"; "+minifiedNote))
		} else {
			jb.close(fmt.Sprintf(rgNoteFmt, minifiedNote))
		}
	} else if skips != nil && len(*skips) > 0 {
		jb.close(fmt.Sprintf(rgNoteFmt, walkrules.Note(*skips)))
	} else {
		jb.close(`]}`)
	}
	if clipped {
		truncated = true
	}
	r.Content = jb.done()
	if truncated {
		r.set("truncated", true)
	}
	return r, nil
}

// rgFileRows 扫描单文件：小文件整读逐行，>8MB 候选走流式（同一遍算法）。
// 二进制文件返回空（跳过）。
func rgFileRows(env *Env, p string, re *regexp.Regexp, rgCtx, maxRows int) ([]rgRow, bool, error) {
	info, err := env.FS.Stat(p)
	if err != nil {
		return nil, false, err
	}

	if info.Size() <= streamThreshold {
		data, err := env.FS.ReadFile(p)
		if err != nil || !isTextContent(data) {
			return nil, false, err
		}
		// 剥除尾随换行产生的空元素，避免 ^$ 等空串模式幻影报出文件末尾一行
		lines := strings.Split(string(data), "\n")
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		idx := 0
		next := func() (int, string, bool) {
			if idx >= len(lines) {
				return 0, "", false
			}
			i := idx
			idx++
			return i + 1, strings.TrimSuffix(lines[i], "\r"), true
		}
		rows, truncated := rgEmit(next, re, rgCtx, maxRows)
		return rows, truncated, nil
	}

	f, err := env.FS.Open(p)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	head, _ := r.Peek(512)
	for n := 0; n < 3 && len(head) > 0 && !utf8.Valid(head); n++ {
		head = head[:len(head)-1]
	}
	if !isTextContent(head) {
		return nil, false, nil
	}
	lineNum := 0
	next := func() (int, string, bool) {
		line, _ := r.ReadString('\n')
		if len(line) == 0 {
			return 0, "", false
		}
		lineNum++
		return lineNum, strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), true
	}
	rows, truncated := rgEmit(next, re, rgCtx, maxRows)
	return rows, truncated, nil
}
