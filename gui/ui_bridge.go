package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/veypi/aic-pod/exec/host"
)

// workspaceUICommandHandler 是 Go host 的 `ui` 命令桥：在工作区 WebView 主框架执行
// 页面注册的 window.__aicHostCommand(name, args)（async 函数，Promise 由 MyGo EvalContext 等待）。
// 原生壳只保留一个常驻 host_id，界面指令统一落到这里，不另开 page 通道。
func workspaceUICommandHandler(ctx context.Context, name string, args map[string]any) (any, error) {
	if appHost == nil {
		return nil, errors.New("host bridge is not initialized")
	}
	win := appHost.window()
	if win == nil || win.Page() == nil {
		return nil, errors.New("workspace window is not ready")
	}
	nameJSON, _ := json.Marshal(name)
	argsJSON, _ := json.Marshal(args)
	if args == nil {
		argsJSON = []byte("{}")
	}
	code := fmt.Sprintf(
		"const __fn = globalThis.__aicHostCommand; if (typeof __fn !== 'function') { throw new Error('aicHost UI bridge (__aicHostCommand) is not ready on workspace page'); }\nreturn await __fn(%s, %s);",
		string(nameJSON), string(argsJSON),
	)
	return win.Page().EvalContext(ctx, code)
}

// 编译期确认与 exec/host 的 UICommandHandler 签名一致。
var _ host.UICommandHandler = workspaceUICommandHandler
