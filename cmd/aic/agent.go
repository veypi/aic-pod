package main

import (
	"context"
	"errors"
	"os"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/creds"
	"github.com/veypi/aic-pod/interact"
	"golang.org/x/term"
)

// agentOptions 是 aic agent 的参数。
type agentOptions struct {
	Agent string `json:"agent" desc:"agent id（缺省取上次选择）"`
}

// runAgent 进入终端交互层（内联 TUI）。凭据 = 设备凭证（config.yaml 的 key），
// 不需要用户登录态；平台只开放 AI 能力面（/api/ai、/api/llm_proxy）。
func runAgent(o agentOptions) error {
	key := creds.Current()
	if key == "" {
		return errors.New("未绑定设备凭证：先 aic bind（凭证走 stdin）或在设备页创建；启动执行层用 aic start")
	}
	c, err := interact.NewClient(cfg.Global.Host, key)
	if err != nil {
		return err
	}
	return interact.Run(context.Background(), c, interact.Options{AgentID: o.Agent})
}

// isTerminal 判定 f 是否真终端（ioctl 判据）。/dev/null 也是字符设备，
// 只看 ModeCharDevice 会把 cron / go test 的 stdin 误判成终端。
func isTerminal(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}

// isInteractiveTTY 只有交互式终端才进终端交互层；管道 / 服务管理器 / CI 一律走 start。
func isInteractiveTTY() bool {
	return isTerminal(os.Stdin)
}
