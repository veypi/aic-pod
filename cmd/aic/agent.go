package main

import (
	"context"
	"errors"
	"os"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/interact"
)

// agentOptions 是 aic agent 的参数。
type agentOptions struct {
	Agent string `json:"agent" desc:"agent id（缺省取上次选择）"`
}

// runAgent 进入终端交互层（REPL）。凭据 = 设备凭证（config.yaml 的 key），
// 不需要用户登录态；平台只开放 AI 能力面（/api/ai、/api/llm_proxy）。
func runAgent(o agentOptions) error {
	if cfg.Global.Key == "" {
		return errors.New("未绑定设备凭证：先 aic bind（凭证走 stdin）或在设备页创建；启动执行层用 aic start")
	}
	c, err := interact.NewClient(cfg.Global.Host, cfg.Global.Key)
	if err != nil {
		return err
	}
	return interact.Run(context.Background(), c, interact.Options{AgentID: o.Agent})
}

// isInteractiveTTY 只有交互式终端才进 REPL；管道 / 服务管理器 / CI 一律走 start。
func isInteractiveTTY() bool {
	st, err := os.Stdin.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
