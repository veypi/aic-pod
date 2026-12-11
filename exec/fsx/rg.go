package fsx

// rg.go — fs 的 rg action：vsh 内建 rg 的薄适配层（2026-12-12 起）。
//
// 此前这里是一份独立的 823 行走查+扫描实现，与 vsh 内建 rg 语义各自漂移。
// 现在搜索与列举都在 vsh rg 上执行（统一 --json message 流；列举是扩展的
// path message），本文件只负责：参数映射、结构化输出与预算、跳过留痕聚合。
//
// 参数映射：
//   - pattern/path/glob/context → rg 的 -e/-g/-C（glob 不含 / 时两边都是
//     basename 匹配；! 前缀排除一致；** 由 vsh rg 原生支持）；
//   - all → --hidden 且不传 --skip-minified；
//   - walkrules（忽略目录/广度/深度上限）→ --ignore-dir/--max-dir-entries/
//     --max-depth，跳过分目录经 {"type":"skip"} message 留痕，聚合成 note；
//   - limit/128KB 输出预算 → 消费侧取消（vsh rg 走查与流水扫描都响应 ctx），
//     「达到 limit 不再走查」的契约保持成立；ReadDir 预取可能在取消前提前
//     读兄弟目录，那属于取消前的 I/O 提前量，不是取消后的继续走查。
// 显式单文件路径：不传 glob/minified/大小上限，对齐 rg 显式路径语义。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/veypi/aic-pod/exec/walkrules"
	"github.com/veypi/vsh"
	gbfs "github.com/veypi/vsh/fs"
)

const rgDefaultLimit = 50
const rgMaxLimit = 200
const rgMaxContext = 10

// 重活观测阈值：扫描文件数或耗时超限即记一行日志。
const (
	rgHeavyScanFiles    = 2000
	rgHeavyScanDuration = 5 * time.Second
)

// rgFSMaxFileSize 是 fs 搜索的单文件内容上限：超出不读内容，记 note。
const rgFSMaxFileSize = 16 << 20 // 16MB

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

// clampNote 把钳制事实写进结果 attrs：仅请求值越界时写入实际生效值。
func clampNote(r *Result, key string, requested *int, applied int) {
	if r == nil || requested == nil || *requested == applied {
		return
	}
	r.set(key, applied)
}

// rgMaxLineBytes 是匹配行内容的单行字节上限。
const rgMaxLineBytes = 4 << 10 // 4KB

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

// hasUpper 报告 pattern 是否含大写字母（smart case 预检用）。
func hasUpper(s string) bool {
	for _, r := range s {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// rgShellQuote 把参数包进单引号（vsh 脚本拼接用）。
func rgShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func fsRg(ctx context.Context, env *Env, p *fsParams) (*Result, error) {
	limit := rgDefaultLimit
	if p.Limit != nil {
		limit = clampInt(*p.Limit, 1, rgMaxLimit)
	}
	rgCtx := 0
	if p.Context != nil {
		rgCtx = clampInt(*p.Context, 0, rgMaxContext)
	}
	listing := p.Pattern == ""
	if listing && rgCtx > 0 {
		return nil, fsErr("rg", "context is only valid for content search (pattern is required)")
	}
	// pattern 预检在本地做：无效正则是参数错误（invalid_argument），与远端
	// 运行期的文件错误区分开。
	pattern := p.Pattern
	if pattern != "" {
		if !hasUpper(pattern) {
			pattern = "(?i)" + pattern
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return nil, fsErr("rg", "invalid pattern: %s", err)
		}
	}
	if p.Depth != nil && *p.Depth < 0 {
		return nil, fsErr("rg", "depth must be nonnegative")
	}

	target := env.Workdir
	if p.Path != "" {
		target = p.Path
	}
	abs, err := env.Resolve(target)
	if err != nil {
		return nil, fsOpErr("rg", err)
	}
	if env.VirtualRoot && abs == "/" {
		return nil, fsErr("rg", `path "/" is a virtual drive list on this host; specify a drive path (e.g. C:/)`)
	}
	release, err := env.acquireWalk(ctx, abs)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := env.CheckPolicy("fs rg", abs, false); err != nil {
		return nil, err
	}
	info, err := env.FS.Stat(abs)
	if err != nil {
		return nil, fsOpErr("rg", err)
	}
	isDir := info.IsDir()

	args := rgBuildArgs(env.walkRules(), p, abs, pattern, isDir, listing, rgCtx)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	collector := newRGCollector(isDir, limit, cancel)
	stderr := &bytes.Buffer{}
	started := time.Now()
	// 退出码 1 = 无匹配、2 = 运行期文件提示：都是部分结果而非调用失败；
	// 参数类失败已在本地预检。
	_ = runVSHRG(runCtx, env, args, collector, stderr)
	if ctx.Err() != nil {
		return nil, fsOpErr("rg", ctx.Err())
	}
	if env.Logf != nil {
		if collector.files >= rgHeavyScanFiles || time.Since(started) >= rgHeavyScanDuration {
			env.Logf("fs rg: scanned %d files in %s (path=%s)", collector.files, time.Since(started).Round(time.Millisecond), abs)
		}
		if stderr.Len() > 0 {
			env.Logf("fs rg: %s", strings.TrimSpace(stderr.String()))
		}
	}

	r := newResult()
	r.Content = collector.result()
	if collector.truncated || collector.clipped {
		r.set("truncated", true)
	}
	clampNote(r, "limit", p.Limit, limit)
	clampNote(r, "context", p.Context, rgCtx)
	return r, nil
}

// rgBuildArgs 组装 vsh rg 参数。深度：walkrules 允许目录层数 ≤ MaxDepth，
// rg 的 --max-depth M 允许目录层数 ≤ M-1，故规则上限 +1；用户 depth 与规则
// 上限同时存在时取更严者。
func rgBuildArgs(rules walkrules.Config, p *fsParams, abs, pattern string, isDir, listing bool, rgCtx int) []string {
	args := []string{"rg", "--json", "--threads", "8"}
	if isDir {
		for _, dir := range rules.IgnoreDirs {
			args = append(args, "--ignore-dir", dir)
		}
		if rules.MaxChildren > 0 {
			args = append(args, "--max-dir-entries", strconv.Itoa(rules.MaxChildren))
		}
		maxDepth := 0
		if rules.MaxDepth > 0 {
			maxDepth = rules.MaxDepth + 1
		}
		if listing && p.Depth != nil && *p.Depth > 0 && (maxDepth == 0 || *p.Depth < maxDepth) {
			maxDepth = *p.Depth
		}
		if maxDepth > 0 {
			args = append(args, "--max-depth", strconv.Itoa(maxDepth))
		}
		if p.All {
			args = append(args, "--hidden")
		} else {
			args = append(args, "--skip-minified")
		}
		args = append(args, "--max-filesize", strconv.Itoa(rgFSMaxFileSize))
		for _, g := range p.Glob {
			args = append(args, "-g", g)
		}
	}
	if listing {
		args = append(args, "--files")
	} else {
		if rgCtx > 0 {
			args = append(args, "-C", strconv.Itoa(rgCtx))
		}
		args = append(args, "-e", pattern)
	}
	return append(args, abs)
}

// runVSHRG 在 env.FS 上起 vsh 会话执行 rg。写方法在适配器上关闭（只读视图）。
func runVSHRG(ctx context.Context, env *Env, args []string, stdout *rgCollector, stderr *bytes.Buffer) error {
	rt, err := vsh.New(vsh.WithFileSystem(vsh.CustomFileSystem(
		gbfs.FactoryFunc(func(context.Context) (gbfs.FileSystem, error) {
			return newUFSReadOnlyFS(env.FS), nil
		}), "/")))
	if err != nil {
		return err
	}
	sess, err := rt.NewSession(ctx)
	if err != nil {
		return err
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = rgShellQuote(a)
	}
	_, err = sess.Exec(ctx, &vsh.ExecutionRequest{
		Script:  strings.Join(quoted, " "),
		WorkDir: "/",
		Stdin:   strings.NewReader(""),
		Stdout:  stdout,
		Stderr:  stderr,
	})
	return err
}

// ---- 输出收集 ----

// rgCollector 消费 rg 的 JSON message 流，组装 fs 的结构化结果；预算/limit
// 到达即 cancel，驱动 vsh 侧走查与扫描停止。
type rgCollector struct {
	isDir  bool
	limit  int
	cancel context.CancelFunc

	jb        *rgJSONBuf
	lineBuf   []byte
	truncated bool
	clipped   bool
	stopped   bool

	rows  int // 已输出的内容行（命中+上下文同池；列举模式为路径条数）
	files int // 见过的文件数（heavy 观测）

	// 当前文件的 chunk 在 end message 时原子写入预算
	chunkOpen  bool
	chunk      strings.Builder
	chunkRows  int
	chunkLines int
	firstFile  bool

	skips     []walkrules.Skip
	minified  int
	oversized int
}

func newRGCollector(isDir bool, limit int, cancel context.CancelFunc) *rgCollector {
	c := &rgCollector{isDir: isDir, limit: limit, cancel: cancel, firstFile: true}
	c.jb = newRGJSONBuf(rgNoteMax)
	c.jb.write(`{"files":[`)
	return c
}

func (c *rgCollector) Write(p []byte) (int, error) {
	c.lineBuf = append(c.lineBuf, p...)
	for {
		idx := bytes.IndexByte(c.lineBuf, '\n')
		if idx < 0 {
			break
		}
		line := c.lineBuf[:idx]
		c.lineBuf = c.lineBuf[idx+1:]
		if len(line) > 0 {
			c.onMessage(line)
		}
	}
	return len(p), nil
}

func (c *rgCollector) stop() {
	if !c.stopped {
		c.stopped = true
		c.truncated = true
		c.cancel()
	}
}

type rgFSMessage struct {
	Type string `json:"type"`
	Data struct {
		Path struct {
			Text string `json:"text"`
		} `json:"path"`
		Lines struct {
			Text string `json:"text"`
		} `json:"lines"`
		LineNumber int    `json:"line_number"`
		Reason     string `json:"reason"`
	} `json:"data"`
}

func (c *rgCollector) onMessage(line []byte) {
	if c.stopped {
		return
	}
	var m rgFSMessage
	if err := json.Unmarshal(line, &m); err != nil {
		return
	}
	switch m.Type {
	case "path":
		c.onPath(m.Data.Path.Text)
	case "skip":
		switch m.Data.Reason {
		case "minified":
			c.minified++
		case "too_large":
			c.oversized++
		case "ignore_dir":
			c.skips = append(c.skips, walkrules.Skip{Path: m.Data.Path.Text, Reason: walkrules.ReasonIgnoreDir})
		default:
			c.skips = append(c.skips, walkrules.Skip{Path: m.Data.Path.Text, Reason: walkrules.Reason(m.Data.Reason)})
		}
	case "begin":
		c.files++
		c.chunkOpen = true
		c.chunk.Reset()
		c.chunkRows = 0
		c.chunkLines = 0
		pathJSON, _ := json.Marshal(m.Data.Path.Text)
		c.chunk.WriteString(`{"path":`)
		c.chunk.Write(pathJSON)
		c.chunk.WriteString(`,"matches":[`)
	case "match", "context":
		if !c.chunkOpen {
			return
		}
		if c.rows >= c.limit {
			c.chunkOpen = false
			c.stop()
			return
		}
		text := strings.TrimSuffix(m.Data.Lines.Text, "\n")
		text = strings.TrimSuffix(text, "\r")
		if len(text) > rgMaxLineBytes {
			text = clipRgText(text)
			c.clipped = true
		}
		if c.chunkLines > 0 {
			c.chunk.WriteString(",")
		}
		c.chunk.WriteString(`{"line":`)
		c.chunk.WriteString(strconv.Itoa(m.Data.LineNumber))
		c.chunk.WriteString(`,"text":`)
		tj, _ := json.Marshal(text)
		c.chunk.Write(tj)
		if m.Type == "context" {
			c.chunk.WriteString(`,"ctx":true`)
		}
		c.chunk.WriteString(`}`)
		c.chunkLines++
		c.rows++
		c.chunkRows++
	case "end":
		if !c.chunkOpen {
			return
		}
		c.chunkOpen = false
		if c.chunkRows == 0 {
			return
		}
		chunk := c.chunk.String() + `]}`
		if !c.firstFile {
			chunk = "," + chunk
		}
		if !c.jb.write(chunk) {
			c.stop()
			return
		}
		c.firstFile = false
		if c.rows >= c.limit && c.isDir {
			c.stop()
		}
	}
}

// onPath 处理列举模式的一条路径。
func (c *rgCollector) onPath(p string) {
	c.files++
	pj, _ := json.Marshal(p)
	s := string(pj)
	if c.rows > 0 {
		s = "," + s
	}
	if !c.jb.write(s) {
		c.stop()
		return
	}
	c.rows++
	if c.rows >= c.limit && c.isDir {
		c.stop()
	}
}

func (c *rgCollector) result() string {
	var notes []string
	if len(c.skips) > 0 {
		notes = append(notes, walkrules.Note(c.skips))
	}
	if c.minified > 0 {
		notes = append(notes, fmt.Sprintf("%d minified files skipped, use all=true to include", c.minified))
	}
	if c.oversized > 0 {
		notes = append(notes, fmt.Sprintf("%d files over %dMB size limit skipped", c.oversized, rgFSMaxFileSize>>20))
	}
	if len(notes) > 0 {
		c.jb.close(fmt.Sprintf(rgNoteFmt, strings.Join(notes, "; ")))
	} else {
		c.jb.close(`]}`)
	}
	return c.jb.done()
}

// rgNoteMax 是 note 尾部的最坏情况长度（预留使正文写满后尾部仍可写）。
const rgNoteMax = `],"note":"9223372036854775807 directories skipped (hidden:9223372036854775807, ignore-dir:9223372036854775807, breadth:9223372036854775807, depth:9223372036854775807); 9223372036854775807 minified files skipped, use all=true to include; 9223372036854775807 files over 9223372036854775807MB size limit skipped"}`

const rgNoteFmt = `],"note":"%s"}`

// rgJSONBuf 是带尾部预留的 JSON 输出缓冲：写满即拒写（内容恒闭合）。
type rgJSONBuf struct {
	b    strings.Builder
	tail string
	max  int
}

func newRGJSONBuf(tail string) *rgJSONBuf {
	return &rgJSONBuf{tail: tail, max: MaxContentBytes - len(tail)}
}

func (j *rgJSONBuf) write(s string) bool {
	if j.b.Len()+len(s) > j.max {
		return false
	}
	j.b.WriteString(s)
	return true
}

func (j *rgJSONBuf) close(end string) {
	j.b.WriteString(end)
}

func (j *rgJSONBuf) done() string {
	return j.b.String()
}
