// Package walkrules 是「目录遍历/索引」的统一跳过规则。
//
// 一处定义、两侧共用：fsx 的 rg/ls 走查（平台 fs 工具，aic 与 aic-pod 共用）
// 与设备端常驻索引（aic-pod/libs/indexer）必须用**同一套**规则——
// 否则索引的候选集会漏掉走查会搜到的文件，用索引加速时结果缺失
// （2026-11-29 实测：vhtml/dist 里 3 个文件因两侧口径不一致而漏掉）。
//
// 三条规则：
//
//  1. 隐藏目录：名字以 "." 开头。rg 默认不搜（--hidden 除外）。
//  2. 自定义忽略目录：依赖树与工具产物（node_modules/vendor/…）。
//     可配置——用户可能有叫 dist/build 的**正经**业务目录，
//     按名字一刀切会误伤（那正是「gitignore 之外再加规则」要避免的）。
//  3. 规模限制：子节点数超上限、或递归深度超上限 → 停止递归该目录。
//     泛化捕获「名字不叫 node_modules 的大树」，也兜住超深目录。
//
// 被跳过的目录必须留痕（记录原因与位置），否则用户无从知道「这里没搜」。
package walkrules

import "strings"

// 默认值：三条规则的缺省口径。
const (
	// DefaultMaxChildren 是规则 3 的广度上限（目录的直接子节点数）。
	//
	// 100 是偏紧的：实测 /Users/veypi/ivec 下子节点 >100 的目录 89 个，
	// 其中 28 个是合法源码目录（vsh/internal/builtins 277 个 Go 文件、
	// vsh 153、vbase/libs/icons/assets/pool 129、vsh/internal/conformance/oils 123）
	// —— 这些会被误切。阈值 500 时只切掉 6 个噪声树 + 3 个垃圾目录
	// （DerivedData / 浏览器 Cache），零合法源码目录。
	DefaultMaxChildren = 500
	// DefaultMaxDepth 是规则 3 的深度上限（相对遍历根，根为 0）。
	DefaultMaxDepth = 10
)

// DefaultIgnoreDirs 是规则 2 的默认忽略目录名。
//
// 刻意**不含** dist/build/target/coverage：这些名字常是用户自己的业务目录
// （"刚好命名一致又有用"），一刀切会误伤。它们要么被 gitignore 覆盖，
// 要么由规则 3 的广度限制兜住。
var DefaultIgnoreDirs = []string{
	"node_modules",
	"vendor",
	"__pycache__",
	"bower_components",
	".next",
	".nuxt",
	".turbo",
	".output",
}

// Reason 是跳过原因。
type Reason string

const (
	// ReasonHidden：隐藏目录（规则 1）。
	ReasonHidden Reason = "hidden"
	// ReasonIgnoreDir：命中自定义忽略目录（规则 2）。
	ReasonIgnoreDir Reason = "ignore-dir"
	// ReasonBreadth：子节点数超上限（规则 3）。
	ReasonBreadth Reason = "breadth"
	// ReasonDepth：递归深度超上限（规则 3）。
	ReasonDepth Reason = "depth"
)

// Config 是三条规则的可配口径。
type Config struct {
	// IgnoreDirs 是规则 2 的目录名集合（nil = 用 DefaultIgnoreDirs）。
	IgnoreDirs []string
	// MaxChildren 是规则 3 的广度上限（<=0 = 不限）。
	MaxChildren int
	// MaxDepth 是规则 3 的深度上限（<=0 = 不限）。
	MaxDepth int

	ignore map[string]bool
}

// Normalize 填好缺省值并预编译忽略目录集合。
func (c Config) Normalize() Config {
	out := c
	if out.IgnoreDirs == nil {
		out.IgnoreDirs = DefaultIgnoreDirs
	}
	if out.MaxChildren <= 0 {
		out.MaxChildren = DefaultMaxChildren
	}
	if out.MaxDepth <= 0 {
		out.MaxDepth = DefaultMaxDepth
	}
	out.ignore = make(map[string]bool, len(out.IgnoreDirs))
	for _, name := range out.IgnoreDirs {
		if name != "" {
			out.ignore[name] = true
		}
	}
	return out
}

// Decision 是一次目录判定的结果。
type Decision struct {
	// Skip 为 true 时停止递归该目录（其下内容不进入搜索/索引）。
	Skip bool
	// Reason 是跳过原因（Skip 为 true 时有效）。
	Reason Reason
	// Detail 是可读的补充说明（如实际的子节点数）。
	Detail string
}

// Dir 判定一个目录是否跳过。
//
// 参数：name = 目录名；depth = 相对遍历根的深度（根为 0）；
// children = 该目录的直接子节点数（调用方读目录时顺手得到）；
// hidden = 是否允许收录隐藏目录（--hidden / all=true）。
func (c Config) Dir(name string, depth, children int, hidden bool) Decision {
	if !hidden && strings.HasPrefix(name, ".") {
		return Decision{Skip: true, Reason: ReasonHidden, Detail: name}
	}
	if c.ignore != nil && c.ignore[name] {
		return Decision{Skip: true, Reason: ReasonIgnoreDir, Detail: name}
	}
	if c.MaxDepth > 0 && depth > c.MaxDepth {
		return Decision{Skip: true, Reason: ReasonDepth, Detail: name}
	}
	if c.MaxChildren > 0 && children > c.MaxChildren {
		return Decision{Skip: true, Reason: ReasonBreadth, Detail: name}
	}
	return Decision{}
}

// DepthAllowed 报告相对**搜索根**的候选路径是否在深度上限内。
//
// 深度上限相对搜索根算，不是相对索引根：用户在 ~/aic 里搜，深度就从 ~/aic
// 起算（索引是按索引根预建的，深度只能在查询时按查询根判定）。
//
// 参数是**文件**相对搜索根的路径（斜杠分隔）。其所在目录层数超过上限即排除
// ——与走查侧一致：走查在目录层数 > MaxDepth 时跳过该目录及其内容。
func (c Config) DepthAllowed(rel string) bool {
	if c.MaxDepth <= 0 || rel == "" || rel == "." {
		return true
	}
	dir := rel
	i := strings.LastIndexByte(dir, '/')
	if i < 0 {
		// 搜索根下的文件：层数 0。
		return true
	}
	dir = dir[:i]
	if dir == "" {
		return true
	}
	return len(strings.Split(dir, "/")) <= c.MaxDepth
}

// Scale 判定规模限制（规则 3）：子节点数超上限、或深度超上限。
//
// 与 Dir 分开：规模限制看的是「目录自己的条目数与所在深度」，与目录名无关
// （Dir 里的名字判定对空名字会误判）。
func (c Config) Scale(depth, children int) Decision {
	if c.MaxDepth > 0 && depth > c.MaxDepth {
		return Decision{Skip: true, Reason: ReasonDepth}
	}
	if c.MaxChildren > 0 && children > c.MaxChildren {
		return Decision{Skip: true, Reason: ReasonBreadth}
	}
	return Decision{}
}

// Skip 记录一次跳过，供结果里留痕（note）。
type Skip struct {
	// Path 是被跳过的目录（相对遍历根的路径）。
	Path string
	// Reason 是跳过原因。
	Reason Reason
	// Detail 是可读补充。
	Detail string
}

// Note 汇总跳过记录，写成一句人话（供 JSON note / 日志）。
//
// 例：3 directories skipped (breadth:2, depth:1)
func Note(skips []Skip) string {
	if len(skips) == 0 {
		return ""
	}
	counts := map[Reason]int{}
	for _, s := range skips {
		counts[s.Reason]++
	}
	var b strings.Builder
	b.WriteString(itoa(len(skips)))
	b.WriteString(" director")
	if len(skips) == 1 {
		b.WriteString("y")
	} else {
		b.WriteString("ies")
	}
	b.WriteString(" skipped")
	order := []Reason{ReasonHidden, ReasonIgnoreDir, ReasonBreadth, ReasonDepth}
	first := true
	for _, r := range order {
		if counts[r] == 0 {
			continue
		}
		if first {
			b.WriteString(" (")
			first = false
		} else {
			b.WriteString(", ")
		}
		b.WriteString(string(r))
		b.WriteString(":")
		b.WriteString(itoa(counts[r]))
	}
	if !first {
		b.WriteString(")")
	}
	return b.String()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
