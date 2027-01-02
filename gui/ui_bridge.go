package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/veypi/aic-pod/exec/host"
)

// workspaceUICommandHandler 是 Go host 的 `tabs` / `ui` 根命令桥：在工作区 WebView 主框架调用
// 页面注册在 window.aicHost.ui 上的回调（ui.tabs(tabId) / ui.exec(tabId, script)，Promise 由 MyGo 等待）。
// 页面侧统一接口内部再交由 SharedWorker（web_host.js）按 tab_id 路由，原生壳不感知也不判断目标页面类型。
func workspaceUICommandHandler(ctx context.Context, req host.UICommandRequest) (string, error) {
	if appHost == nil {
		return "", errors.New("host bridge is not initialized")
	}
	win := appHost.window()
	if win == nil || win.Page() == nil {
		return "", errors.New("workspace window is not ready")
	}
	var code string
	tabJSON, _ := json.Marshal(req.TabID)
	if req.Op == host.UIOpTabs {
		code = fmt.Sprintf("const u = globalThis.aicHost && globalThis.aicHost.ui; if (!u || typeof u.tabs !== 'function') { throw new Error('window.aicHost.ui bridge is not ready on workspace page'); }\nreturn JSON.stringify(await u.tabs(%s));", string(tabJSON))
	} else {
		scriptJSON, _ := json.Marshal(req.Script)
		ctxObj := map[string]string{}
		if req.UserID != "" {
			ctxObj["userId"] = req.UserID
		}
		if req.SessionID != "" {
			ctxObj["sessionId"] = req.SessionID
		}
		if req.AgentID != "" {
			ctxObj["agentId"] = req.AgentID
		}
		ctxJSON, _ := json.Marshal(ctxObj)
		code = fmt.Sprintf(
			"const u = globalThis.aicHost && globalThis.aicHost.ui; if (!u || typeof u.exec !== 'function') { throw new Error('window.aicHost.ui bridge is not ready on workspace page'); }\nreturn await u.exec(%s, %s, %s);",
			string(tabJSON), string(scriptJSON), string(ctxJSON),
		)
	}
	res, err := win.Page().EvalContext(ctx, code)
	if err != nil {
		return "", err
	}
	if s, ok := res.(string); ok {
		return s, nil
	}
	b, err := json.Marshal(res)
	return string(b), err
}

// 编译期确认与 exec/host 的 UICommandHandler 签名一致。
var _ host.UICommandHandler = workspaceUICommandHandler
