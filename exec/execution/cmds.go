package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/veypi/vsh/commands"
)

// PlatformDeps 平台命令依赖（cmds.go）。零值可用：未注入的能力降级为可读
// 报错（命令存在、help 自答、执行提示该端不可用）。Tasks 由 NewEngine 自动
// 接线，调用方无需填。
type PlatformDeps struct {
	// Tasks 后台任务登记表（引擎注入）。
	Tasks *TaskTable
	// Discoverable 命令发现展示过滤（§2.2 展示过滤，不是执行白名单）：
	// host/cloud 只展示核心自定义指令；nil = 展示全部（page——没有本机
	// 命令环境可供假定）。未列出的指令照常可执行。
	Discoverable func(name string) bool
	// Grant 执行授权修改（sessionKey=调用会话；domain: fs/net/ssh/cmd；
	// target: 路径/host:port/命令名；permanent=true 落盘永久生效——仅 host
	// 支持，cloud 无 permanent 档应拒绝）。返回给用户的可读结果文案；
	// 拒绝/失败返回 error。调用前已检查可信 grant_approved（cmds.go 门）。
	Grant func(ctx context.Context, sessionKey, domain, target string, permanent bool) (string, error)
	// GrantStatus 返回各域授权姿态与规则表（grant status——只读，不要求
	// grant_approved）。nil = 降级报错。
	GrantStatus func(ctx context.Context, sessionKey string) (string, error)
	// SSH is host-only. Nil implementations are never registered on cloud/page.
	SSH SSHDeps
	// Pull/Push 设备↔平台云盘文件传输（host-only；/fs/cloud HTTP 面 + 设备凭证，
	// device-key-migration：替代已删除的 NATS fetch 通道）。nil 不注册（cloud/page）。
	Pull, Push commands.CommandFunc
	// CommandManagement 是 host 可选的 commands 管理面。无参发现始终由通用
	// cmdCommands 执行；有子命令（含 --help）时委托此处理器，cloud/page 不注入。
	CommandManagement commands.CommandFunc
}

type SSHDeps struct {
	SSH, SCP, SFTP commands.CommandFunc
}

// RegisterPlatformCommands 注册通用平台命令：commands / bg / grant /
// ssh 族 / pull / push。cloud 专属命令（sessions/list_hosts/send_user）由
// 各平台在引擎建好后通过 Registry 自行注册。
func RegisterPlatformCommands(reg *commands.Registry, deps PlatformDeps) error {
	list := []commands.Command{commands.DefineCommand("commands", deps.cmdCommands)}
	add := func(name string, fn commands.CommandFunc) { list = append(list, commands.DefineCommand(name, fn)) }
	if deps.Tasks != nil {
		add("bg", deps.cmdBG)
	}
	if deps.Grant != nil || deps.GrantStatus != nil {
		add("grant", deps.cmdGrant)
	}
	for _, c := range []struct {
		name string
		run  commands.CommandFunc
	}{
		{"ssh", deps.SSH.SSH}, {"scp", deps.SSH.SCP}, {"sftp", deps.SSH.SFTP},
		{"pull", deps.Pull}, {"push", deps.Push},
	} {
		if c.run != nil {
			add(c.name, c.run)
		}
	}
	for _, cmd := range list {
		if err := reg.RegisterGuarded(cmd); err != nil {
			return err
		}
	}

	return nil
}

// helpRequested 判定 help 诉求（--help/-h/help 首参）。
func helpRequested(args []string) bool {
	if len(args) == 0 {
		return false
	}
	return args[0] == "--help" || args[0] == "-h" || args[0] == "help"
}

// cmdCommands 列出命令（发现入口：exec 工具描述引导 commands +
// <cmd> --help）。host/cloud 经 Discoverable 只展示核心自定义指令（常见
// 内建不占发现目录；未列出的指令照常可执行——这是展示过滤不是白名单）；
// page（Discoverable=nil）展示全部已注册指令。
func (d PlatformDeps) cmdCommands(ctx context.Context, inv *commands.Invocation) error {
	if len(inv.Args) > 0 && d.CommandManagement != nil {
		return d.CommandManagement(ctx, inv)
	}
	if helpRequested(inv.Args) {
		fmt.Fprintln(inv.Stdout, "usage: commands — list commands available in this environment (run <cmd> --help for usage)")
		return nil
	}
	if inv.GetRegisteredCommands == nil {
		return commands.Exitf(inv, 1, "commands: registry unavailable")
	}
	for _, name := range inv.GetRegisteredCommands() {
		if d.Discoverable != nil && !d.Discoverable(name) {
			continue
		}
		fmt.Fprintln(inv.Stdout, name)
	}
	return nil
}

const bgHelp = `usage:
  bg list [--json]        列出本会话的后台任务（状态/日志路径）
  bg wait <id> [秒] [--json]  有界等待任务并报告其状态（共享本次 exec 前台预算）
  bg kill <id>            终止任务（与 cancel 同一执行句柄；等它真正停下，不理取消会如实报错）

后台任务只有一个来源：exec 前台等待超时自动转入。想主动后台执行，把 exec 的 timeout
设为 1（秒）——调用立即返回任务 id，脚本在后台继续跑（墙钟上限 30 分钟）。
日志路径按端发布：host 运行中即可读；cloud vfs 在结束后发布并出现在终态 bg 快照。
输出不占消息：路径可见后用 fs read 或 cat/tail 读取。`

// bgJSON 是 bg list/wait --json 的固定输出形状（§4.5 黄金样例）：
// id/state/script/output/error_output 恒在；已完成时有 exit_code。
// state ∈ running/done/timeout/killed/kill-unresponsive/error。
type bgJSON struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	Script      string `json:"script"`
	Output      string `json:"output"`
	ErrorOutput string `json:"error_output"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	Err         string `json:"error,omitempty"`
}

func taskJSON(t Task) bgJSON {
	j := bgJSON{ID: t.ID, State: t.Status, Script: t.Command, Output: t.LogOut, ErrorOutput: t.LogErr, Err: t.Err}
	if t.Status != "running" && t.Status != "kill-unresponsive" {
		code := t.ExitCode
		j.ExitCode = &code
	}
	return j
}

func writeJSON(inv *commands.Invocation, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	fmt.Fprintln(inv.Stdout, string(raw))
	return nil
}

func (d PlatformDeps) cmdBG(ctx context.Context, inv *commands.Invocation) error {
	if len(inv.Args) == 0 || helpRequested(inv.Args) {
		fmt.Fprintln(inv.Stdout, bgHelp)
		return nil
	}
	if d.Tasks == nil {
		return commands.Exitf(inv, 1, "bg: task table unavailable on this endpoint")
	}
	owner, session := OwnerFromContext(ctx), SessionFromContext(ctx)
	// --json 任意位置生效。
	jsonOut := false
	args := make([]string, 0, len(inv.Args))
	for _, a := range inv.Args {
		if a == "--json" {
			jsonOut = true
			continue
		}
		args = append(args, a)
	}
	if len(args) == 0 {
		fmt.Fprintln(inv.Stdout, bgHelp)
		return nil
	}
	switch args[0] {
	case "list":
		tasks := d.Tasks.List(owner, session)
		if jsonOut {
			out := make([]bgJSON, 0, len(tasks))
			for _, t := range tasks {
				out = append(out, taskJSON(t))
			}
			return writeJSON(inv, out)
		}
		if len(tasks) == 0 {
			fmt.Fprintln(inv.Stdout, "(no background tasks)")
			return nil
		}
		for _, t := range tasks {
			fmt.Fprintf(inv.Stdout, "%s\t%s\texit=%d\t%s\t%s\n", t.ID, t.Status, t.ExitCode, t.LogOut, t.Command)
		}
		return nil
	case "wait":
		if len(args) < 2 {
			return commands.Exitf(inv, 2, "usage: bg wait <id> [seconds] [--json]")
		}
		// 禁止等待自身（后台执行里的 wait 只查询——等待链不派生）。
		if id := CurrentRunID(ctx); id != "" && id == args[1] {
			return commands.Exitf(inv, 2, "bg wait: cannot wait on self (%s)", args[1])
		}
		// 有界等待（§2.4）：实际等待 = min(指定秒数, 本次 exec 剩余前台预算
		// 减 1 秒)；预算不足或在后台执行时（WaitBudgetRemaining ok=false）
		// 显式秒数同样归零——只查询不阻塞（阻塞会把整单 exec 耗到转后台，
		// 等待链反而膨胀）。同一脚本多次 wait 共用剩余预算。
		wait := time.Duration(0)
		if len(args) >= 3 {
			sec, err := strconv.Atoi(args[2])
			if err != nil || sec < 0 {
				return commands.Exitf(inv, 2, "bg wait: invalid seconds %q", args[2])
			}
			if remain, ok := WaitBudgetRemaining(ctx); ok {
				wait = time.Duration(sec) * time.Second
				if wait > remain {
					wait = remain
				}
			}
		} else if remain, ok := WaitBudgetRemaining(ctx); ok {
			wait = remain
		}
		task, err := d.Tasks.Wait(ctx, args[1], wait, owner, session)
		if err != nil {
			return commands.Exitf(inv, 1, "%s", err)
		}
		if jsonOut {
			if err := writeJSON(inv, taskJSON(task)); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(inv.Stdout, "%s\t%s\texit=%d\t%s\t%s\n", task.ID, task.Status, task.ExitCode, task.LogOut, task.Command)
			if task.Err != "" {
				fmt.Fprintf(inv.Stdout, "error: %s\n", task.Err)
			}
		}
		if task.Status == "running" {
			return nil // 预算到期但任务仍在跑：退出码 0、状态透出
		}
		if task.ExitCode != 0 {
			return &commands.ExitError{Code: task.ExitCode}
		}
		return nil
	case "kill":
		if len(args) < 2 {
			return commands.Exitf(inv, 2, "usage: bg kill <id>")
		}
		if err := d.Tasks.Kill(args[1], owner, session); err != nil {
			return commands.Exitf(inv, 1, "%s", err)
		}
		fmt.Fprintf(inv.Stdout, "%s killed\n", args[1])
		return nil
	default:
		return commands.Exitf(inv, 2, "bg: unknown subcommand %q\n%s", args[0], bgHelp)
	}
}

const grantHelp = `usage:
  grant status                          查看各域授权姿态与规则表（只读）
  grant fs <路径> [--permanent]        授权文件访问（默认会话级临时授权；--permanent 落盘永久生效）
  grant net <host:port> [--permanent]  授权网络目标访问（host；cloud 网络默认放行，无授权档）
  grant ssh <host:port> [--permanent]  授权 SSH 目标访问（host）
  grant cmd <命令名> [--permanent]     授权原生命令（host；授予解释器 = 授予该进程一切能力）

查看 status 或帮助无需审批；包含授权申请的脚本在发送前审批（grant_approved），
无批准事实时本命令报 permission_denied、规则不变。`

func (d PlatformDeps) cmdGrant(ctx context.Context, inv *commands.Invocation) error {
	if len(inv.Args) == 0 || helpRequested(inv.Args) {
		fmt.Fprintln(inv.Stdout, grantHelp)
		return nil
	}
	// status 只读查询（不要求 grant_approved）。
	if inv.Args[0] == "status" {
		if d.GrantStatus == nil {
			return commands.Exitf(inv, 1, "grant: status query is not available on this end")
		}
		text, err := d.GrantStatus(ctx, SessionFromContext(ctx))
		if err != nil {
			return commands.Exitf(inv, 1, "grant status: %s", err)
		}
		fmt.Fprintln(inv.Stdout, text)
		return nil
	}
	// grant 修改入口（唯一安全边界，§3.1）：每次实际写规则前读取可信
	// 上下文——覆盖字面、变量拼接、命令替换、eval/source 与嵌套脚本
	//（都执行到这里）。无批准事实直接 permission_denied，规则不变，
	// 不暂停、不转 waiting、不重放脚本。
	if !GrantApprovedFromContext(ctx) {
		return commands.Exitf(inv, 126, "permission_denied: modifying grants requires approval — ask the user to approve this script, then retry once it has been approved (grant_approved)")
	}
	// --permanent 任意位置生效（grant fs /x --permanent / grant --permanent fs /x）。
	permanent := false
	args := make([]string, 0, len(inv.Args))
	for _, a := range inv.Args {
		if a == "--permanent" {
			permanent = true
			continue
		}
		args = append(args, a)
	}
	if len(args) < 2 {
		return commands.Exitf(inv, 2, "usage: grant <fs|net|ssh|cmd> <target> [--permanent]")
	}
	domain, target := args[0], args[1]
	switch domain {
	case "fs", "net", "ssh", "cmd":
	default:
		return commands.Exitf(inv, 2, "grant: unknown domain %q (supported: fs/net/ssh/cmd)", domain)
	}
	if d.Grant == nil {
		return commands.Exitf(inv, 1, "grant: the grant channel is not available on this end")
	}
	msg, err := d.Grant(ctx, SessionFromContext(ctx), domain, target, permanent)
	if err != nil {
		return commands.Exitf(inv, 1, "grant %s %s: %s", domain, target, err)
	}
	if msg == "" {
		msg = fmt.Sprintf("grant %s %s: granted", domain, target)
	}
	fmt.Fprintln(inv.Stdout, msg)
	return nil
}
