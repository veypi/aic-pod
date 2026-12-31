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

	"github.com/veypi/aic-pod/core/protocol"
	"github.com/veypi/aic-pod/exec/execution"
	"github.com/veypi/aic-pod/exec/rtc"
	"github.com/veypi/vsh/commands"
)

// UICommandHandler 把界面命令（tabs / open / close / reload / screenshot / highlight / win）
// 交给宿主原生界面桥（Desktop 工作区 WebView 或壳内界面）执行，返回可 JSON 序列化的结果。
// args 已合并 --input JSON 与标量 flag（数字 flag 自动转 number，布尔转 bool）。
type UICommandHandler func(ctx context.Context, name string, args map[string]any) (any, error)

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

// registerUICommands 注册根命令 `ui`（避免与宿主 OS `open` 命令撞名）。
// 用法：
//
//	ui tabs
//	ui open --input '{"url":"/agents/1","tab_id":2}'
//	ui open --url /agents/1 --tab_id 0
//	ui screenshot --input '{"win_id":"main"}'
//	ui win <win_id> <command> --input '<json>'   （转发 name="win"，args 带 win_id/command）
func (c *Client) registerUICommands(reg *commands.Registry) error {
	return reg.RegisterGuarded(commands.DefineCommand("ui", c.runUICommand))
}

const uiCommandHelp = `usage: ui <command> [flags | --input JSON]
commands:
  tabs
  open --url <url> [--tab_id N]
  close --id <id> [--all]
  reload --id <id>
  screenshot [--win_id id] [--output path]
  highlight --win_id id --selector sel [--desc text] [--clear]
  win <win_id> <command> [--input JSON]
flags: --key value 标量参数（数字/布尔自动识别）或 --input '<json>' / --input -（stdin JSON）`

func (c *Client) runUICommand(ctx context.Context, inv *commands.Invocation) error {
	args := inv.Args
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprintln(inv.Stdout, uiCommandHelp)
		return nil
	}
	sub := args[0]
	switch sub {
	case "tabs", "open", "close", "reload", "screenshot", "highlight", "win":
	default:
		return commands.Exitf(inv, 2, "ui: unknown command %q", sub)
	}
	parsed, err := parseUIFlags(inv, args[1:])
	if err != nil {
		return commands.Exitf(inv, 2, "ui %s: %v", sub, err)
	}
	if sub == "win" {
		if len(parsed.positional) < 2 {
			return commands.Exitf(inv, 2, "usage: ui win <win_id> <command> [--input JSON]")
		}
		parsed.args["win_id"] = parsed.positional[0]
		parsed.args["command"] = parsed.positional[1]
	} else if len(parsed.positional) > 0 {
		return commands.Exitf(inv, 2, "ui %s: unexpected positional argument %q", sub, parsed.positional[0])
	}
	delete(parsed.args, "input")

	h := c.getUIHandler()
	if h == nil {
		return commands.Exitf(inv, 127, "ui: interface bridge is not available on this host")
	}
	res, err := h(ctx, sub, parsed.args)
	if err != nil {
		return commands.Exitf(inv, 1, "ui %s: %v", sub, err)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return commands.Exitf(inv, 1, "ui %s: encode result: %v", sub, err)
	}
	fmt.Fprintln(inv.Stdout, string(raw))
	return nil
}

type parsedUIFlags struct {
	args       map[string]any
	positional []string
}

func parseUIFlags(inv *commands.Invocation, argv []string) (*parsedUIFlags, error) {
	out := &parsedUIFlags{args: map[string]any{}}
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if tok == "--" {
			out.positional = append(out.positional, argv[i+1:]...)
			break
		}
		if !strings.HasPrefix(tok, "--") {
			out.positional = append(out.positional, tok)
			continue
		}
		keyVal := strings.TrimPrefix(tok, "--")
		key := keyVal
		val := ""
		hasInline := false
		if eq := strings.IndexByte(keyVal, '='); eq >= 0 {
			key, val, hasInline = keyVal[:eq], keyVal[eq+1:], true
		}
		if key == "input" {
			raw := val
			if !hasInline {
				if i+1 >= len(argv) {
					return nil, fmt.Errorf("--input requires a JSON value or '-'")
				}
				i++
				raw = argv[i]
			}
			if raw == "-" {
				b, err := io.ReadAll(io.LimitReader(inv.Stdin, 4<<20))
				if err != nil {
					return nil, err
				}
				raw = string(b)
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				return nil, fmt.Errorf("--input must be a JSON object: %w", err)
			}
			for k, v := range m {
				out.args[k] = v
			}
			continue
		}
		if !hasInline {
			if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "--") {
				i++
				val = argv[i]
			} else {
				// 无值 flag 视为布尔 true（如 --all / --clear）
				out.args[key] = true
				continue
			}
		}
		out.args[key] = scalarFlagValue(val)
	}
	return out, nil
}

func scalarFlagValue(s string) any {
	if s == "true" {
		return true
	}
	if s == "false" {
		return false
	}
	if n, err := strconv.Atoi(s); err == nil && len(s) < 10 {
		return n
	}
	return s
}

// CallHost 是 Go 侧本地 aicHost 异步接口：目标是自身 host_id（或空）时本地直接执行；
// 目标是远端 host 时经 WebRTC aic_rtc/1（票据由平台 Ed25519 签发）调用对端工具分发器。
// 上层不感知直连还是 WebRTC。
func (c *Client) CallHost(ctx context.Context, targetHostID string, req protocol.Request, grantApproved bool) (*protocol.Response, error) {
	if targetHostID == "" || targetHostID == c.hostID {
		caller := protocol.Caller{Subject: c.uid, Origin: execution.SessionFromContext(ctx), ConnectionID: "local", GrantApproved: grantApproved}
		r := c.HandleTool(ctx, caller, req)
		return &r, nil
	}
	conn, err := c.getOrOpenRemoteConn(ctx, targetHostID)
	if err != nil {
		return nil, err
	}
	return conn.Request(ctx, req, grantApproved)
}

func (c *Client) getOrOpenRemoteConn(ctx context.Context, targetHostID string) (*rtc.ToolConn, error) {
	c.rtcConnsMu.Lock()
	if c.rtcConns == nil {
		c.rtcConns = map[string]*rtc.ToolConn{}
	}
	conn := c.rtcConns[targetHostID]
	c.rtcConnsMu.Unlock()
	if conn != nil {
		// 快速探活：channel 仍 open 则直接复用（失败请求上层重试一次）
		return conn, nil
	}
	if err := c.startRTC(); err != nil {
		return nil, err
	}
	c.rtcMu.RLock()
	svc := c.rtcSvc
	c.rtcMu.RUnlock()
	if svc == nil {
		return nil, fmt.Errorf("RTC service unavailable")
	}
	sessionID := execution.SessionFromContext(ctx)
	platformHost := strings.TrimRight(c.options().Host, "/")
	opened, err := svc.OpenTools(ctx, rtc.DialOptions{
		TargetHostID: targetHostID,
		SessionID:    sessionID,
		GetTicket: func(gctx context.Context, pcID, fp, connID string) (string, error) {
			tok, err := c.bearerToken(gctx)
			if err != nil {
				return "", err
			}
			body, _ := json.Marshal(map[string]any{
				"pc_id": pcID, "fingerprint": fp, "connection_id": connID,
				"session_id": sessionID, "caller_host_id": c.hostID,
			})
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
	if err != nil {
		return nil, err
	}
	c.rtcConnsMu.Lock()
	if old := c.rtcConns[targetHostID]; old != nil {
		_ = old.Close()
	}
	c.rtcConns[targetHostID] = opened
	c.rtcConnsMu.Unlock()
	return opened, nil
}
