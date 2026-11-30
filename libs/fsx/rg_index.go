package fsx

import (
	"context"
	"path"
	"regexp/syntax"
	"runtime"
	"strings"
	"sync"

	"github.com/veypi/aic-pod/libs/walkrules"
	"github.com/veypi/vsh/commands"
)

// rgIndexLiteral extracts a required literal without changing match semantics.
// The indexed paths are only candidates; rgFileRows still reads current content.
func rgIndexLiteral(pattern string) (string, bool) {
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return "", false
	}
	literal := requiredFSLiteral(re)
	return literal, len([]rune(literal)) >= 3
}

func requiredFSLiteral(re *syntax.Regexp) string {
	if re == nil {
		return ""
	}
	switch re.Op {
	case syntax.OpLiteral:
		return string(re.Rune)
	case syntax.OpCapture:
		return requiredFSLiteral(re.Sub[0])
	case syntax.OpPlus:
		return requiredFSLiteral(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min > 0 {
			return requiredFSLiteral(re.Sub[0])
		}
	case syntax.OpConcat:
		best := ""
		for _, sub := range re.Sub {
			if literal := requiredFSLiteral(sub); len(literal) > len(best) {
				best = literal
			}
		}
		return best
	}
	return ""
}

func rgIndexedContent(ctx context.Context, env *Env, root, pattern string, globs []string, hidden bool, depth *int, skips *[]walkrules.Skip) (rgFileIter, bool) {
	if env.FileIndex == nil {
		return nil, false
	}
	literal, ok := rgIndexLiteral(pattern)
	if !ok {
		return nil, false
	}
	candidates, ok := env.FileIndex.Candidates(ctx, commands.FileIndexQuery{Root: root, Literals: []string{literal}, IncludeHidden: hidden})
	if !ok {
		return nil, false
	}
	return rgIndexedIterator(env, root, candidates, globs, hidden, rgDepthValue(depth), skips), true
}

func rgIndexedFiles(ctx context.Context, env *Env, root string, globs []string, hidden bool, depth int, skips *[]walkrules.Skip) (rgFileIter, bool) {
	if env.FileIndex == nil {
		return nil, false
	}
	candidates, ok := env.FileIndex.Candidates(ctx, commands.FileIndexQuery{Root: root, FilesOnly: true, IncludeHidden: hidden})
	if !ok {
		return nil, false
	}
	return rgIndexedIterator(env, root, candidates, globs, hidden, depth, skips), true
}

func rgDepthValue(depth *int) int {
	if depth == nil {
		return 0
	}
	return *depth
}

func rgIndexedIterator(env *Env, root string, candidates, globs []string, hidden bool, depth int, skips *[]walkrules.Skip) rgFileIter {
	return func(yield func(string) bool) error {
		rules := env.walkRules()
		filtered := make([]string, 0, len(candidates))
		deepSkipped := make(map[string]bool)
		for _, name := range candidates {
			rel, ok := rgFSRelative(root, name)
			if !ok || rel == "." {
				continue
			}
			if !rgFSDepthAllowed(rel, depth) {
				continue
			}
			// 深度上限相对**搜索根**（rules.MaxDepth），不是索引根：用户在
			// ~/aic 里搜，深度就从 ~/aic 起算（索引按索引根预建，深度只能在
			// 查询时按查询根判）。被排除的目录要留痕——用户得知道「那里没搜」。
			if !rules.DepthAllowed(rel) {
				dir := path.Dir(rel)
				if dir != "." && !deepSkipped[dir] {
					deepSkipped[dir] = true
					if skips != nil {
						*skips = append(*skips, walkrules.Skip{Path: dir, Reason: walkrules.ReasonDepth})
					}
				}
				continue
			}
			if rgFSSkipped(env, rel, hidden) {
				continue
			}
			if !globOK(globs, path.Base(name)) {
				continue
			}
			if err := env.CheckPolicy("fs rg", name, false); err != nil {
				continue
			}
			filtered = append(filtered, name)
		}

		valid := make([]bool, len(filtered))
		jobs := make(chan int)
		var wg sync.WaitGroup
		for range min(8, len(filtered)) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range jobs {
					info, err := env.FS.Stat(filtered[i])
					valid[i] = err == nil && !info.IsDir()
				}
			}()
		}
		for i := range filtered {
			jobs <- i
		}
		close(jobs)
		wg.Wait()
		for i, name := range filtered {
			if valid[i] && !yield(name) {
				return errRgStop
			}
		}
		return nil
	}
}

func rgFSRelative(root, name string) (string, bool) {
	root = path.Clean(root)
	name = path.Clean(name)
	if root == name || (runtime.GOOS == "windows" && strings.EqualFold(root, name)) {
		return ".", true
	}
	prefix := strings.TrimSuffix(root, "/") + "/"
	if len(name) < len(prefix) {
		return "", false
	}
	if !strings.HasPrefix(name, prefix) && (runtime.GOOS != "windows" || !strings.EqualFold(name[:len(prefix)], prefix)) {
		return "", false
	}
	return name[len(prefix):], true
}

func rgFSDepthAllowed(rel string, depth int) bool {
	if depth <= 0 {
		return true
	}
	dir := path.Dir(rel)
	if dir == "." {
		return true
	}
	return len(strings.Split(dir, "/")) < depth
}

// skippedDirsReporter 是常驻索引可选实现的接口：报告它因跳过规则而
// 未收录的目录（用于搜索结果留痕——用户得知道「那里没搜」）。
//
// 不改 vsh 的 commands.FileIndex 契约（那是外部仓），而是在本仓用可选
// 接口探测：索引没实现就当作没有跳过记录。
type skippedDirsReporter interface {
	// SkippedDirs 返回该根下被跳过的目录（相对根的路径 + 原因）。
	SkippedDirs(root string) []walkrules.Skip
}

// indexSkippedDirs 取索引记录的跳过目录（索引没实现该接口 → 空）。
func indexSkippedDirs(env *Env, root string) []walkrules.Skip {
	if env == nil || env.FileIndex == nil {
		return nil
	}
	reporter, ok := env.FileIndex.(skippedDirsReporter)
	if !ok {
		return nil
	}
	return reporter.SkippedDirs(root)
}

// rgFSSkipped 判定候选路径是否应被跳过（隐藏目录 + 自定义忽略目录）。
//
// 口径与走查（rgWalkDepthRules）一致，且与设备端索引同规则
// （libs/walkrules）：否则索引候选集与走查集会不一致 → 漏结果。
func rgFSSkipped(env *Env, rel string, hidden bool) bool {
	rules := env.walkRules()
	components := strings.Split(rel, "/")
	for i, component := range components {
		if i < len(components)-1 {
			if rules.Dir(component, i+1, 0, hidden).Skip {
				return true
			}
			continue
		}
		if !hidden && strings.HasPrefix(component, ".") {
			return true
		}
	}
	return false
}
