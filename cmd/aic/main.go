// AIC CLI — 部署在 PC (Windows/macOS/Linux) 上的 host agent，通过 NATS 连接 AIC 平台。
//
// 主命令：交互式 TTY = `agent`（REPL），非交互 = `start`（非前台）；
// 子命令：`start` / `stop` / `restart` / `status`（执行层生命周期）、`agent`（终端交互层）、
// `config get|set`（读写本机设置，JSON 走 stdin/stdout）、`bind` / `unbind`（绑定凭证走 stdin）、
// `version`（打印客户端版本）。`start` 在桌面终端里带界面（执行层 + MyGo 窗口同进程），
// 其余形态（-foreground / 托管 / 无头）只跑执行层。
// 临时参数走 flag（AutoRegister），永久生效用户直接改配置文件
// （$HOME/.aic/config.yaml，cli/desktop 共享，cfg 包）。
//
// 配置解析由 vigo/flags 承担（AutoRegister 自动注册 flag + env，只需配置结构体）：
//
//	flag：-host / -key / -work_dir / -exec_timeout / -home_path
//	env ：HOST / KEY / WORK_DIR / EXEC_TIMEOUT / HOME_PATH
//
// 解析链：显式 flag > env > 配置文件（config.yaml）> 结构体 default tag
// 日志统一 vigo/logv（console + 文件双写；日志查看读同一文件）。
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/creds"
	pod "github.com/veypi/aic-pod/exec/pod"
	"github.com/veypi/aic-pod/gui"
	"github.com/veypi/vigo/flags"
	"github.com/veypi/vigo/logv"
)

func main() {
	// 状态根不可用（HOME 缺失 / AIC_STATE_DIR 非法）直接失败：静默降级会写错地方。
	if _, err := cfg.StateDir(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	// 日志：console（终端）+ 文件（cfg.LogPath，get_log 数据源）。
	// 子命令的 stdout 是机器可读输出（config get / ensure 的 JSON、status 的文本），日志必须只走 stderr/文件——否则调用方
	// JSON.parse 会被前导日志行污染（日志文件不可写、配置读取告警都会写日志，
	// 2026-12-10 桌面端 ensure 因此静默失败、凭证写不进 config.yaml）。
	hasSubcommand := len(os.Args) > 1
	console := logv.ConsoleWriter()
	if hasSubcommand {
		console = os.Stderr
		// LogWriter 初始化自身也可能告警；在那一刻 stdout 仍只能是结果。
		logv.SetLogger(logv.NewLogger(os.Stderr))
	}
	if lw, err := cfg.LogWriter(); err != nil {
		logv.Warn().Msgf("log file writer: %v", err)
		logv.SetLogger(logv.NewLogger(console))
	} else {
		logv.SetLogger(logv.NewLogger(console, lw))
	}

	cmd := flags.New("aic", "AIC host agent (local client)")
	cmd.AutoRegister(cfg.Global)
	// 分层配置（core/cfg/layered.go）：global_config.yaml 打底 + 当前服务器层覆盖。
	// 先迁移旧单文件，再把分层结果整体赋给 Global；之后 cmd.Parse 叠加 env/flag
	// （applyDefaults 只填零值字段，不会冲掉已加载的配置）。不再 cmd.ConfigFile——
	// 那只读 global 层，会丢掉服务器层的凭证与授权。
	if err := cfg.MigrateLegacy(); err != nil {
		logv.Warn().Msgf("legacy config migration: %v", err)
	}
	var loadedHost string
	if loaded, err := cfg.LoadFile(); err == nil {
		*cfg.Global = *loaded
		loadedHost = loaded.Host
	}

	// 子命令（2026-09-22 去本地管理 API）：设置面与绑定直接读写分层配置，
	// 无端口、无 code、无常驻本地管理服务。
	cfgCmd := cmd.SubCommand("config", "read or write config.yaml")
	cfgCmd.SubCommand("get", "print effective configuration as JSON").Command = func() error { return runConfigGet() }
	cfgCmd.SubCommand("set", "apply settings JSON from stdin to config.yaml").Command = func() error { return runConfigSet() }
	cmd.SubCommand("bind", "save the platform credential from stdin to config.yaml").Command = func() error { return runBind() }
	cmd.SubCommand("unbind", "clear the platform credential").Command = func() error { return runUnbind() }
	cmd.SubCommand("version", "print the client version").Command = func() error {
		fmt.Println(cfg.Version)
		return nil
	}

	// 生命周期：只管理执行层（pod）实例，与交互层正交。
	startOpts := lifecycleOptions{}
	startCmd := cmd.SubCommand("start", "start the execution layer (exec)")
	startCmd.AutoRegister(&startOpts)
	startCmd.AllowArgs()
	startCmd.Command = func() error { return runStart(startOpts, startCmd.Args()) }

	restartOpts := lifecycleOptions{}
	restartCmd := cmd.SubCommand("restart", "restart the execution layer (exec)")
	restartCmd.AutoRegister(&restartOpts)
	restartCmd.AllowArgs()
	restartCmd.Command = func() error { return runRestart(restartOpts, restartCmd.Args()) }

	stopCmd := cmd.SubCommand("stop", "stop the execution layer (exec)")
	stopCmd.AllowArgs()
	stopCmd.Command = func() error { return runStop(stopCmd.Args()) }

	cmd.SubCommand("status", "print execution layer status").Command = func() error { return runStatus() }

	agentOpts := agentOptions{}
	agentCmd := cmd.SubCommand("agent", "terminal agent (REPL)")
	agentCmd.AutoRegister(&agentOpts)
	agentCmd.Command = func() error { return runAgent(agentOpts) }

	// 主命令：交互式 TTY → Agent REPL；非交互（管道 / 服务管理器 / CI）→ start（非前台）。
	// 自动化路径一律写显式命令：unit / plist / Docker 用 `aic start -foreground`。
	cmd.Command = func() error {
		// .app 启动（Finder / Dock / open -a）：直接进界面，不看 TTY；失败要有原生对话框
		// （没有终端可看，静默退出等于点了没反应）。
		if launchedAsApp() {
			err := runStart(lifecycleOptions{}, nil)
			if err != nil {
				detail := "详情见 ~/.aic/aic.log。"
				if errors.Is(err, errInstanceRunning) {
					detail = "桌面版与无界面执行层共用 ~/.aic 状态。要接管：先在终端执行 aic stop，或用 AIC_STATE_DIR 另起一个实例。\n" + detail
				}
				gui.Alert(err.Error(), detail)
			}
			return err
		}
		if isInteractiveTTY() {
			return runAgent(agentOptions{})
		}
		return runStart(lifecycleOptions{}, nil)
	}

	if err := cmd.Parse(); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		logv.Error().Msg(err.Error())
		os.Exit(2)
	}
	// env/flag 覆盖了 host 时，LoadFile 按旧 host 加载的 key 与新 host 不匹配——
	// 清空让 reconcile 重新派生（否则拿旧服务器的凭证连新服务器，NATS 必 Authorization Violation）。
	if loadedHost != "" && cfg.Global.Host != loadedHost {
		cfg.Global.Key = ""
	}
	cfg.Global.ApplyConfigIssues(cmd.ConfigIssues())
	for _, issue := range cmd.ConfigIssues() {
		logv.Warn().Msgf("configuration issue (%s, %s): %s", issue.Source, issue.Field, issue.Reason)
	}
	if err := cfg.Global.ValidateAuth(); err != nil {
		logv.Warn().Msg("device tools disabled: invalid authorization configuration; repair local settings")
	}
	if err := cmd.Run(); err != nil {
		logv.Error().Msg(err.Error())
		os.Exit(1)
	}
}

// runCmd 无界面前台运行：启动 host 会话（key 非空自动连平台），阻塞等待 SIGINT/SIGTERM。
// 本机设置面 = config.yaml（`aic config get|set` 或直接编辑）。
func runCmd() error {
	if err := pod.Start(); err != nil {
		return err
	}
	defer pod.Stop()

	logv.Info().Msgf("aic %s (host=%s)", cfg.Version, cfg.Global.Host)
	if creds.Current() == "" {
		// 未绑定 → 提示配置凭证（不退出）
		logv.Warn().Msg("no key — set key in config.yaml (or `aic bind`) to connect the platform")
	}

	// 阻塞等待 SIGINT/SIGTERM
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	logv.Info().Msg("shutting down...")
	return nil
}
