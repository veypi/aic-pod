// Package vhtmlcmd 把 vhtml 工具面（github.com/veypi/vhtml/toolkit）注册成
// vsh 虚拟命令。cloud（aic）与设备（aic-pod）经 execution.NewRegistry 共用同一
// 注册点，两端命令面一致。
//
// 与 jq / awk / html-to-markdown 相同的形态：纯 Go、无宿主接触面——文件读写全部
// 走 Invocation.FS（过宿主 FS 适配器的规则表与配额），不 fork 子进程、不要求
// 本机装 Node 或 Go 工具链。检查逻辑由 toolkit 内嵌的 goja 虚拟机执行。
package vhtmlcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	stdfs "io/fs"
	"os"
	"strings"

	"github.com/veypi/vhtml/toolkit"
	"github.com/veypi/vsh/commands"
)

const helpText = `vhtml — vhtml 工具面（进程内虚拟命令，无需 Node / 本机 Go 工具链）

用法：
  vhtml check [--json] [路径...]
  vhtml i18n scan [-ui 目录] [-output 文件] [--verbose] [--autoremove] [--dry-run]
  vhtml i18n add  [-ui 目录] [-output 文件] [-json '{...}' | 位置参数 | stdin 管道]
  vhtml --help

子命令：
  check   静态检查模板：表达式语法 / 指令拼写 / vslot 配对 / 标签结构
          --json   输出 findings 数组（默认每行一条 <file>:<line>:<col> [E|W] <kind>: <message>）
          路径缺省为当前目录；目录递归收集 .html，跳过 node_modules / dist / .git
          退出码：0 无发现；1 有发现（E/W 任一）；2 工具故障
  i18n    国际化管理（扫描入口缺省 ui，翻译文件缺省 {ui}/langs.json）
          scan    扫描 $t key，报告缺失/未引用/空值，并回写排序后的 langs.json
                  --verbose 列全量；--autoremove 删除未引用与空值 key（_ 前缀永不删除）
                  --dry-run 只报告、不写回（云端技能包等只读审计）
          add     合并翻译：-json 参数 > 位置参数 > stdin 管道
          注意：scan 与 add 都会写 langs.json，需要目标路径的写权限；只读审计用 --dry-run

说明：本地开发服务器（vhtml serve）不作为虚拟命令提供。
`

var errNoAddInput = errors.New("未提供 JSON 数据（可用 -json / 位置参数 / stdin 管道）")

// Register 注册 vhtml 虚拟命令。名字已被占用时返回错误，不静默覆盖。
func Register(reg commands.CommandRegistry) error {
	if reg == nil {
		return nil
	}
	if _, exists := reg.Lookup("vhtml"); exists {
		return errors.New(`command "vhtml" already registered`)
	}
	return reg.Register(commands.DefineCommand("vhtml", run))
}

func run(ctx context.Context, inv *commands.Invocation) error {
	if len(inv.Args) == 0 || isHelp(inv.Args[0]) {
		_, err := io.WriteString(stdout(inv), helpText)
		return err
	}
	switch inv.Args[0] {
	case "check":
		return runCheck(ctx, inv, inv.Args[1:])
	case "i18n":
		return runI18n(ctx, inv, inv.Args[1:])
	default:
		return commands.Exitf(inv, toolkit.ExitTool,
			"vhtml: 不支持的子命令 %q（可用：check / i18n；serve 仅本地 CLI）", inv.Args[0])
	}
}

func runCheck(ctx context.Context, inv *commands.Invocation, args []string) error {
	jsonMode := false
	var paths []string
	for _, arg := range args {
		switch {
		case arg == "--json":
			jsonMode = true
		case isHelp(arg):
			_, err := io.WriteString(stdout(inv), helpText)
			return err
		case strings.HasPrefix(arg, "-"):
			return commands.Exitf(inv, toolkit.ExitTool, "vhtml check: 未知选项 %q", arg)
		default:
			paths = append(paths, arg)
		}
	}
	if inv.FS == nil {
		return commands.Exitf(inv, toolkit.ExitTool, "vhtml check: 命令文件系统不可用")
	}

	res, err := toolkit.Check(ctx, invFS{inv: inv}, toolkit.CheckOptions{
		Paths:  paths,
		Stderr: stderr(inv),
	})
	if err != nil {
		return commands.Exitf(inv, toolkit.ExitTool, "vhtml check: %v", err)
	}
	// 没有任何可检查文件：警告已在 stderr，stdout 不输出 OK 行，退出码 0。
	if res.Files == 0 {
		return nil
	}

	if jsonMode {
		err = toolkit.WriteJSON(stdout(inv), res.Findings)
	} else {
		err = toolkit.WriteText(stdout(inv), res.Findings)
	}
	if err != nil {
		if commands.BrokenPipe(err) {
			return &commands.ExitError{Code: 141}
		}
		return err
	}
	if code := toolkit.ExitCode(res.Findings, nil); code != toolkit.ExitOK {
		return &commands.ExitError{Code: code}
	}
	return nil
}

// i18nFlags 是 vsh 侧 i18n 的最小选项面（语言列表等用内置默认，不外露）。
type i18nFlags struct {
	ui         string
	output     string
	verbose    bool
	autoRemove bool
	dryRun     bool
	json       string
	positional []string
}

func (f i18nFlags) options() toolkit.I18nOptions {
	opts := toolkit.DefaultI18nOptions()
	if f.ui != "" {
		opts.Entry = f.ui
	}
	if f.output != "" {
		opts.Output = f.output
	}
	opts.Verbose = f.verbose
	opts.AutoRemove = f.autoRemove
	opts.DryRun = f.dryRun
	return opts
}

// parseI18nFlags 解析 -x value / --x value / -x=value 形式；未知选项报错。
// allowJSON / allowDryRun 控制哪些选项只对特定子命令开放。
func parseI18nFlags(args []string, allowJSON, allowDryRun bool) (i18nFlags, error) {
	var f i18nFlags
	for idx := 0; idx < len(args); idx++ {
		arg := args[idx]
		if isHelp(arg) {
			return f, errHelpRequested
		}
		if !strings.HasPrefix(arg, "-") {
			f.positional = append(f.positional, arg)
			continue
		}
		name := strings.TrimLeft(arg, "-")
		value := ""
		hasValue := false
		if eq := strings.Index(name, "="); eq >= 0 {
			value, hasValue = name[eq+1:], true
			name = name[:eq]
		}
		consumed := false
		takeValue := func() (string, error) {
			if hasValue {
				return value, nil
			}
			if idx+1 >= len(args) {
				return "", fmt.Errorf("选项 -%s 需要参数", name)
			}
			consumed = true
			return args[idx+1], nil
		}
		switch name {
		case "ui":
			v, err := takeValue()
			if err != nil {
				return f, err
			}
			f.ui = v
		case "output":
			v, err := takeValue()
			if err != nil {
				return f, err
			}
			f.output = v
		case "json":
			if !allowJSON {
				return f, fmt.Errorf("未知选项 %q", arg)
			}
			v, err := takeValue()
			if err != nil {
				return f, err
			}
			f.json = v
		case "verbose":
			f.verbose = true
		case "autoremove":
			f.autoRemove = true
		case "dry-run":
			if !allowDryRun {
				return f, fmt.Errorf("未知选项 %q", arg)
			}
			f.dryRun = true
		default:
			return f, fmt.Errorf("未知选项 %q", arg)
		}
		if consumed {
			idx++
		}
	}
	return f, nil
}

var errHelpRequested = errors.New("help requested")

func runI18n(ctx context.Context, inv *commands.Invocation, args []string) error {
	if len(args) == 0 {
		return commands.Exitf(inv, toolkit.ExitTool, "vhtml i18n: 需要子命令 scan 或 add")
	}
	if isHelp(args[0]) {
		_, err := io.WriteString(stdout(inv), helpText)
		return err
	}
	switch args[0] {
	case "scan":
		return runI18nScan(ctx, inv, args[1:])
	case "add":
		return runI18nAdd(ctx, inv, args[1:])
	default:
		return commands.Exitf(inv, toolkit.ExitTool,
			"vhtml i18n: 不支持的子命令 %q（可用：scan / add）", args[0])
	}
}

func runI18nScan(ctx context.Context, inv *commands.Invocation, args []string) error {
	flags, err := parseI18nFlags(args, false, true)
	if errors.Is(err, errHelpRequested) {
		_, werr := io.WriteString(stdout(inv), helpText)
		return werr
	}
	if err != nil {
		return commands.Exitf(inv, toolkit.ExitTool, "vhtml i18n scan: %v", err)
	}
	if inv.FS == nil {
		return commands.Exitf(inv, toolkit.ExitTool, "vhtml i18n scan: 命令文件系统不可用")
	}
	if err := toolkit.I18nScan(ctx, invFS{inv: inv}, flags.options(), stdout(inv)); err != nil {
		return commands.Exitf(inv, toolkit.ExitTool, "vhtml i18n scan: %v", err)
	}
	return nil
}

func runI18nAdd(ctx context.Context, inv *commands.Invocation, args []string) error {
	flags, err := parseI18nFlags(args, true, false)
	if errors.Is(err, errHelpRequested) {
		_, werr := io.WriteString(stdout(inv), helpText)
		return werr
	}
	if err != nil {
		return commands.Exitf(inv, toolkit.ExitTool, "vhtml i18n add: %v", err)
	}
	if inv.FS == nil {
		return commands.Exitf(inv, toolkit.ExitTool, "vhtml i18n add: 命令文件系统不可用")
	}
	input, err := readAddInput(flags, inv)
	if err != nil {
		return commands.Exitf(inv, toolkit.ExitTool, "vhtml i18n add: %v", err)
	}
	if len(input) == 0 {
		return commands.Exitf(inv, toolkit.ExitTool, "vhtml i18n add: %v", errNoAddInput)
	}
	if _, err := toolkit.I18nAdd(ctx, invFS{inv: inv}, flags.options(), input, stdout(inv)); err != nil {
		return commands.Exitf(inv, toolkit.ExitTool, "vhtml i18n add: %v", err)
	}
	return nil
}

// readAddInput 优先级：-json 参数 > 位置参数 > stdin 管道。
func readAddInput(f i18nFlags, inv *commands.Invocation) (map[string]map[string]interface{}, error) {
	var input map[string]map[string]interface{}
	parse := func(raw string) error {
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			return fmt.Errorf("解析 JSON 失败: %w", err)
		}
		return nil
	}

	if f.json != "" {
		if err := parse(f.json); err != nil {
			return nil, err
		}
		return input, nil
	}
	if len(f.positional) > 0 {
		if err := parse(strings.Join(f.positional, " ")); err != nil {
			return nil, err
		}
		return input, nil
	}
	if inv.Stdin == nil {
		return nil, errNoAddInput
	}
	if err := json.NewDecoder(inv.Stdin).Decode(&input); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errNoAddInput
		}
		return nil, fmt.Errorf("解析 stdin JSON 失败: %w", err)
	}
	return input, nil
}

func isHelp(arg string) bool {
	return arg == "-h" || arg == "--help"
}

func stdout(inv *commands.Invocation) io.Writer {
	if inv == nil || inv.Stdout == nil {
		return io.Discard
	}
	return inv.Stdout
}

func stderr(inv *commands.Invocation) io.Writer {
	if inv == nil || inv.Stderr == nil {
		return io.Discard
	}
	return inv.Stderr
}

// invFS 把 toolkit.FileSystem 映射到 Invocation.FS：相对路径由 CommandFS 按
// 会话工作目录解析，读写都过宿主的 FS 适配器（授权与配额在适配器内）。
type invFS struct {
	inv *commands.Invocation
}

func (f invFS) ReadFile(ctx context.Context, name string) ([]byte, error) {
	return f.inv.FS.ReadFile(ctx, name)
}

func (f invFS) Stat(ctx context.Context, name string) (stdfs.FileInfo, error) {
	return f.inv.FS.Stat(ctx, name)
}

func (f invFS) ReadDir(ctx context.Context, name string) ([]stdfs.DirEntry, error) {
	return f.inv.FS.ReadDir(ctx, name)
}

func (f invFS) WriteFile(ctx context.Context, name string, data []byte, perm stdfs.FileMode) error {
	file, err := f.inv.FS.OpenFile(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func (f invFS) MkdirAll(ctx context.Context, name string, perm stdfs.FileMode) error {
	return f.inv.FS.MkdirAll(ctx, name, perm)
}

var _ toolkit.FileSystem = invFS{}
