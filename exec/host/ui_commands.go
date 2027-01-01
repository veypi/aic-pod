package host

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
	"github.com/veypi/aic-pod/exec/execution"
	"github.com/veypi/aic-pod/exec/rtc"
	"github.com/veypi/vsh/commands"
)

const (
	UIOpTabs   = "tabs"
	UIOpScript = "script"
)

// UICommandRequest 是原生 host 界面命令的唯一输入：要么查询 tab 列表（Op="tabs"），
// 要么把一段 async JavaScript 脚本送到 TabID 对应的页面执行（Op="script"，TabID=0 为默认/活跃 tab）。
// 具体 UI 命令（open/close/win 子窗口函数等）不映射为 vsh 参数，而是在 script 内由页面命令表承载。
type UICommandRequest struct {
	Op        string
	TabID     int
	Script    string
	UserID    string
	SessionID string
	AgentID   string
}

// UICommandHandler 把界面命令交给宿主原生界面桥（Desktop 工作区 WebView 等）执行，返回文本结果。
// 路由与 tab_id 分配由桥内页面/worker 统一负责，原生壳只负责送达。
type UICommandHandler func(ctx context.Context, req UICommandRequest) (string, error)

func (c *Client) SetUICommandHandler(h UICommandHandler) {
	c.uiMu.Lock()
	c.uiHandler = h
	c.uiMu.Unlock()
}

func (c *Client) getUIHandler() UICommandHandler {
	c.uiMu.RLock()
	defer c.uiMu.RUnlock()
	return c.uiHandler
}

// registerUICommands 注册根命令 `tabs`（查 tab）与 `ui`（在指定 tab 执行 JS 脚本）。
// ui 故意不叫 open 等具体名字，避免与宿主 OS 命令撞名；也不再维护 UI 子命令白名单。
func (c *Client) registerUICommands(reg *commands.Registry) error {
	if err := reg.RegisterGuarded(commands.DefineCommand("tabs", c.runTabsCommand)); err != nil {
		return err
	}
	return reg.RegisterGuarded(commands.DefineCommand("ui", c.runUICommand))
}

const tabsCommandHelp = "usage: tabs [--tab_id N]\n无参：返回全部 tab 及其窗口列表 [{tab_id,title,url,active,windows}]；指定 --tab_id N：只返回该 tab 的窗口列表 [{id,title,url,mode,minimized}]。"

const uiCommandHelp = `usage: ui [--tab_id N] (--script '<js>' | --script - | --input '{"script":...,"tab_id":N}')
在指定 tab 页面主线程执行 async JavaScript 函数体（默认 --tab_id 0 = 活跃/默认 tab）。
--script - 从 stdin 读取脚本。脚本内部可用页面自身的 commands()、win(id).command(data) 与原生 UI 函数。
示例：
  ui --script 'return await commands()'
  ui --tab_id 2 --script 'return await open({url:"/agents/1"})'
  echo 'return 1+1' | ui --script -`

func (c *Client) runTabsCommand(ctx context.Context, inv *commands.Invocation) error {
	tabID := 0
	for i := 0; i < len(inv.Args); i++ {
		tok := inv.Args[i]
		if tok == "--help" || tok == "-h" {
			fmt.Fprintln(inv.Stdout, tabsCommandHelp)
			return nil
		}
		if tok == "--tab_id" || strings.HasPrefix(tok, "--tab_id=") {
			val := ""
			if strings.Contains(tok, "=") {
				val = strings.SplitN(tok, "=", 2)[1]
			} else {
				if i+1 >= len(inv.Args) {
					return commands.Exitf(inv, 2, "tabs: --tab_id requires an integer")
				}
				i++
				val = inv.Args[i]
			}
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return commands.Exitf(inv, 2, "tabs: invalid --tab_id %q", val)
			}
			tabID = n
			continue
		}
		return commands.Exitf(inv, 2, "tabs: unexpected argument %q", tok)
	}
	h := c.getUIHandler()
	if h == nil {
		return commands.Exitf(inv, 127, "tabs: interface bridge is not available on this host")
	}
	res, err := h(ctx, UICommandRequest{Op: UIOpTabs, TabID: tabID})
	if err != nil {
		return commands.Exitf(inv, 1, "tabs: %v", err)
	}
	fmt.Fprintln(inv.Stdout, res)
	return nil
}

func (c *Client) runUICommand(ctx context.Context, inv *commands.Invocation) error {
	var tabID int
	var script string
	for i := 0; i < len(inv.Args); i++ {
		tok := inv.Args[i]
		switch {
		case tok == "--help" || tok == "-h":
			fmt.Fprintln(inv.Stdout, uiCommandHelp)
			return nil
		case tok == "--tab_id" || tok == "--tab_id=" || strings.HasPrefix(tok, "--tab_id="):
			val := ""
			if strings.Contains(tok, "=") {
				val = strings.SplitN(tok, "=", 2)[1]
			} else {
				if i+1 >= len(inv.Args) {
					return commands.Exitf(inv, 2, "ui: --tab_id requires an integer")
				}
				i++
				val = inv.Args[i]
			}
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return commands.Exitf(inv, 2, "ui: invalid --tab_id %q", val)
			}
			tabID = n
		case tok == "--script" || strings.HasPrefix(tok, "--script="):
			val := ""
			if strings.Contains(tok, "=") {
				val = strings.SplitN(tok, "=", 2)[1]
			} else {
				if i+1 >= len(inv.Args) {
					return commands.Exitf(inv, 2, "ui: --script requires a value or '-'")
				}
				i++
				val = inv.Args[i]
			}
			if val == "-" {
				b, err := io.ReadAll(io.LimitReader(inv.Stdin, 4<<20))
				if err != nil {
					return commands.Exitf(inv, 1, "ui: read script from stdin: %v", err)
				}
				val = string(b)
			}
			script = val
		case tok == "--input" || strings.HasPrefix(tok, "--input="):
			raw := ""
			if strings.Contains(tok, "=") {
				raw = strings.SplitN(tok, "=", 2)[1]
			} else {
				if i+1 >= len(inv.Args) {
					return commands.Exitf(inv, 2, "ui: --input requires a JSON object or '-'")
				}
				i++
				raw = inv.Args[i]
			}
			if raw == "-" {
				b, err := io.ReadAll(io.LimitReader(inv.Stdin, 4<<20))
				if err != nil {
					return commands.Exitf(inv, 1, "ui: read --input from stdin: %v", err)
				}
				raw = string(b)
			}
			var m struct {
				TabID  *int   `json:"tab_id"`
				Script string `json:"script"`
			}
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				return commands.Exitf(inv, 2, "ui: --input must be JSON object with script: %v", err)
			}
			if m.TabID != nil {
				if *m.TabID < 0 {
					return commands.Exitf(inv, 2, "ui: tab_id must be >= 0")
				}
				tabID = *m.TabID
			}
			if m.Script != "" {
				script = m.Script
			}
		default:
			return commands.Exitf(inv, 2, "ui: unexpected argument %q — pass script via --script, e.g. ui --script 'return await commands()' (see ui --help)", tok)
		}
	}
	if strings.TrimSpace(script) == "" {
		return commands.Exitf(inv, 2, "ui: script is required (use --script or --input)")
	}
	h := c.getUIHandler()
	if h == nil {
		return commands.Exitf(inv, 127, "ui: interface bridge is not available on this host")
	}
	res, err := h(ctx, UICommandRequest{Op: UIOpScript, TabID: tabID, Script: script, UserID: execution.OwnerFromContext(ctx), SessionID: execution.SessionFromContext(ctx), AgentID: execution.AgentFromContext(ctx)})
	if err != nil {
		return commands.Exitf(inv, 1, "ui: %v", err)
	}
	fmt.Fprintln(inv.Stdout, res)
	return nil
}

// CallHost 是 Go 侧本地 aicHost 异步接口：目标是自身 host_id（或空）时本地直接执行；
// 目标是远端 host 时经 WebRTC aic_rtc/1（票据由平台 Ed25519 签发）调用对端工具分发器。
// 上层不感知直连还是 WebRTC。
func (c *Client) CallHost(ctx context.Context, targetHostID string, req protocol.Request) (*protocol.Response, error) {
	if targetHostID == "" || targetHostID == c.hostID {
		caller := protocol.Caller{
			Direct: true, Subject: c.uid, Origin: execution.SessionFromContext(ctx), AgentID: execution.AgentFromContext(ctx), ConnectionID: "local-ui",
			Expiry: func() time.Time { return time.Now().Add(time.Minute) },
		}
		if req.Protocol == "" {
			req.Protocol = protocol.ToolProtocol
		}
		if req.ID == "" {
			req.ID = protocol.NewID("r_")
		}
		r := c.HandleTool(ctx, caller, req)
		return &r, nil
	}
	key := remoteToolConnKey(targetHostID, execution.SessionFromContext(ctx), execution.AgentFromContext(ctx))
	conn, err := c.getOrOpenRemoteConn(ctx, targetHostID)
	if err != nil {
		return nil, err
	}
	resp, err := conn.Request(ctx, req)
	if err != nil && conn.Closed() {
		c.evictRemoteConn(key, conn)
	}
	return resp, err
}

// directTicketBody 组装直连票据请求：open 票据 connID 为空时必须省略 connection_id，
// 否则服务端把非空指针指向空串并按非法 ID 拒绝。
func directTicketBody(pcID, fp, connID, sessionID, agentID, callerHostID string) map[string]any {
	body := map[string]any{"pc_id": pcID, "fingerprint": fp}
	if connID != "" {
		body["connection_id"] = connID
	}
	if sessionID != "" {
		body["session_id"] = sessionID
	}
	if agentID != "" {
		body["agent_id"] = agentID
	}
	if callerHostID != "" {
		body["caller_host_id"] = callerHostID
	}
	return body
}

// remoteToolConn 缓存项绑定创建它的 rtc.Service：换钥重建或 stopRTC 后旧 svc 的 conn 一律不复用。
type remoteToolConn struct {
	svc  *rtc.Service
	conn *rtc.ToolConn
}

// remoteToolConnKey 按目标与调用方会话/Agent 隔离连接缓存：票据租约绑定的 session/agent
// 决定被叫侧 caller.Origin/AgentID（工作目录、AIC_* 与 session grant 归属），不同会话不得共用。
func remoteToolConnKey(targetHostID, sessionID, agentID string) string {
	return targetHostID + "\x00" + sessionID + "\x00" + agentID
}

type pendingRemoteConn struct {
	done chan struct{}
	conn *rtc.ToolConn
	err  error
}

func (c *Client) clearRemoteConns(svc *rtc.Service) {
	c.rtcConnsMu.Lock()
	for key, entry := range c.rtcConns {
		if entry.svc == svc {
			delete(c.rtcConns, key)
		}
	}
	c.rtcConnsMu.Unlock()
}

func (c *Client) evictRemoteConn(key string, conn *rtc.ToolConn) {
	c.rtcConnsMu.Lock()
	if entry, ok := c.rtcConns[key]; ok && entry.conn == conn {
		delete(c.rtcConns, key)
	}
	c.rtcConnsMu.Unlock()
}

func (c *Client) getOrOpenRemoteConn(ctx context.Context, targetHostID string) (*rtc.ToolConn, error) {
	svc, err := c.ensureRTC()
	if err != nil {
		return nil, err
	}
	sessionID := execution.SessionFromContext(ctx)
	agentID := execution.AgentFromContext(ctx)
	key := remoteToolConnKey(targetHostID, sessionID, agentID)
	platformHost := strings.TrimRight(c.options().Host, "/")
	return c.getOrOpenRemoteConnWith(ctx, svc, key, func(openCtx context.Context) (*rtc.ToolConn, error) {
		return svc.OpenTools(openCtx, rtc.DialOptions{
			TargetHostID: targetHostID,
			SessionID:    sessionID,
			GetTicket: func(gctx context.Context, pcID, fp, connID string) (string, error) {
				tok, err := c.bearerToken(gctx)
				if err != nil {
					return "", err
				}
				body, _ := json.Marshal(directTicketBody(pcID, fp, connID, sessionID, agentID, c.hostID))
				req, err := http.NewRequestWithContext(gctx, http.MethodPost, platformHost+"/api/hosts/"+targetHostID+"/direct-tickets", bytes.NewReader(body))
				if err != nil {
					return "", err
				}
				req.Header.Set("Authorization", "Bearer "+tok)
				req.Header.Set("Content-Type", "application/json")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					return "", err
				}
				defer resp.Body.Close()
				if resp.StatusCode/100 != 2 {
					b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
					return "", fmt.Errorf("direct-tickets HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
				}
				var out struct {
					Ticket string `json:"ticket"`
				}
				if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
					return "", err
				}
				return out.Ticket, nil
			},
		})
	})
}

// getOrOpenRemoteConnWith 按 key 复用已认证连接；并发同 key 冷启动用 in-flight 占位合并为一次拨号。
func (c *Client) getOrOpenRemoteConnWith(ctx context.Context, svc *rtc.Service, key string, open func(context.Context) (*rtc.ToolConn, error)) (*rtc.ToolConn, error) {
	c.rtcConnsMu.Lock()
	if cached := c.rtcConns[key]; cached.conn != nil && cached.svc == svc && !cached.conn.Closed() {
		c.rtcConnsMu.Unlock()
		return cached.conn, nil
	}
	if pending, ok := c.rtcOpening[key]; ok {
		c.rtcConnsMu.Unlock()
		select {
		case <-pending.done:
			return pending.conn, pending.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if c.rtcConns == nil {
		c.rtcConns = map[string]remoteToolConn{}
	}
	if c.rtcOpening == nil {
		c.rtcOpening = map[string]*pendingRemoteConn{}
	}
	pending := &pendingRemoteConn{done: make(chan struct{})}
	c.rtcOpening[key] = pending
	c.rtcConnsMu.Unlock()

	opened, err := open(ctx)
	c.rtcMu.RLock()
	sameSvc := c.rtcSvc == svc
	c.rtcMu.RUnlock()

	c.rtcConnsMu.Lock()
	delete(c.rtcOpening, key)
	if err == nil {
		if sameSvc && !opened.Closed() {
			c.rtcConns[key] = remoteToolConn{svc: svc, conn: opened}
		} else {
			opened = nil
			err = protocol.Fail("unreachable", "RTC service changed while opening connection")
		}
	}
	pending.conn, pending.err = opened, err
	c.rtcConnsMu.Unlock()
	close(pending.done)
	return opened, err
}
