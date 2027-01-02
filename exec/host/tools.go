package host

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/veypi/aic-pod/core/protocol"

	"path/filepath"
	"runtime"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/veypi/aic-pod/exec/execution"
	"github.com/veypi/aic-pod/exec/fsx"
	"github.com/veypi/aic-pod/exec/hostfs"
)

func (c *Client) initTools() {
	if c.initErr = c.initFilesystem(); c.initErr != nil {
		return
	}
	reg, err := execution.NewRegistry()
	if err != nil {
		c.initErr = err
		return
	}
	// 平台命令先占位（RegisterGuarded 撞名即拒）：之后服务登记撞名只会被
	// 拒并记日志跳过；反过来（服务先登记）会让撞名的平台命令注册失败、
	// initErr 直接打挂整机（Connect 返回 initErr）。
	c.vsh.engine, c.initErr = c.buildVSHEngine(reg)
	if c.initErr != nil {
		return
	}
	// 技能包与 owner 手工服务统一由 command hub 装配；MCP 只是其中一种协议。
	c.cmds = newCommandHub(c, reg)
	// 官方设备包启动定版（browser/cua），必须在首次 reload 之前。
	if err := c.preinstallCommandPackages(); err != nil {
		c.logf("commands: preinstall failed: %v", err)
	}
	if err := c.cmds.reload(); err != nil {
		c.logf("commands: initial registration failed: %v", err)
	}
	watchCtx, watchCancel := context.WithCancel(context.Background())
	c.configWatch.mu.Lock()
	c.configWatch.watchCancel = watchCancel
	c.configWatch.mu.Unlock()
	go c.watchCommandConfig(watchCtx)
}

// DisconnectTools 断连清理：取消该连接发起的前台执行（后台任务继续，
// 其取消显式走 cancel/bg kill；stream 随 RTC 通道关闭由对端清理），并只回收
// 该连接创建的字节源。授权 owner 仍按 Subject+Origin 共享，其他 RTC/NATS 不受影响。
func (c *Client) DisconnectTools(caller protocol.Caller) {
	if engine, err := c.engine(); err == nil {
		engine.Tasks.CancelConnection(caller.ConnectionID)
	}
	if c.bytes != nil {
		c.bytes.CloseCreator(hostfs.Creator(caller))
	}
}

func (c *Client) handleToolsMsg(msg *nats.Msg) {
	response := c.HandleNATS(context.Background(), msg.Subject, msg.Data)
	raw, err := json.Marshal(response)
	if err == nil {
		err = msg.Respond(raw)
	}
	if err != nil {
		c.logf("Tool request: %v", err)
	}
}

func (c *Client) handleFS(ctx context.Context, caller protocol.Caller, in *protocol.FSInvocation) (any, error) {
	if c.perms.err("fs") != nil {
		return nil, protocol.Fail("permission_denied", "Device filesystem authorization configuration is invalid; repair local settings")
	}
	if in.Method == "text" {
		env := &fsx.Env{
			FS:          c.files.View(ctx, caller),
			Workdir:     filepath.ToSlash(c.options().WorkDir),
			ImageData:   true, // host 端图片经 image_data 返回（§2.2）
			VirtualRoot: runtime.GOOS == "windows",
			Rules:       c.options().WalkRules,
			Gate:        c.fsGate(caller.Origin),
			WalkPolicy:  c.walkPolicy,
			Logf:        c.logf,
		}
		result, err := fsx.RunAction(ctx, env, in.Action, in.Args)
		// FS 层失败按需归类（not_found / permission_denied / filesystem_error），
		// 其余交给 AsFault（internal 等）。
		return result, fsFault(err)
	}
	return c.files.Handle(ctx, caller, in.Method, in.Args)
}

func (c *Client) dispatch(ctx context.Context, caller protocol.Caller, r protocol.Request) protocol.Response {
	if err := r.Validate(); err != nil {
		return protocol.Reply(r.Protocol, r.ID, nil, err)
	}
	if err := caller.Validate(ctx); err != nil {
		return protocol.Reply(r.Protocol, r.ID, nil, err)
	}
	// 文件代理原有 fs-only 范围继续有效：不能借文件入口执行命令。
	if caller.Scope == "fs" && r.Action != protocol.ActionFS {
		return protocol.Reply(r.Protocol, r.ID, nil, protocol.Fail("permission_denied", "File proxy only permits fs"))
	}
	var v any
	var err error
	switch r.Action {
	case protocol.ActionExec:
		if r.Exec.NoSandbox && !caller.GrantApproved {
			return protocol.Reply(r.Protocol, r.ID, nil, protocol.Fail("permission_denied", "Unsandboxed execution requires approval"))
		}
		v, err = c.execScript(ctx, caller, r.ID, r.Exec)
	case protocol.ActionFS:
		v, err = c.handleFS(ctx, caller, r.FS)
	case protocol.ActionCancel:
		v, err = c.cancelExec(caller, r.CancelID)
	default:
		err = protocol.Fail("unsupported", "Unknown transport action")
	}
	return protocol.Reply(r.Protocol, r.ID, v, err)
}

// HandleNATS 是 NATS 工具请求入口（签名信封可信转发）：验签 → 身份 →
// nonce 去重 → 分发。granted_level 纵深检查已删除；grant_approved 随签名
// 信封进入可信调用上下文。
// NearbyRelayHandler 在父设备上把已验签的中继请求交给目标附属设备。
// 实现必须按 HostID 找到自己已配对的子设备，不能信任请求方另行声明路由。
type NearbyRelayHandler interface {
	HandleNearbyNATS(context.Context, protocol.NatsRequest) protocol.Response
}

// NearbyPresenceProvider 由可选的 Relay 提供附属状态；父客户端只上报其真实通道表。
type NearbyPresenceProvider interface {
	AttachedPresence() []protocol.AttachedPresence
}

func (c *Client) HandleNATS(ctx context.Context, subject string, data []byte) protocol.Response {
	var r protocol.NatsRequest
	if err := protocol.Decode(data, &r); err != nil {
		return protocol.Reply(protocol.ToolProtocol, "", nil, err)
	}
	destination, err := protocol.HostToolReqSubject(c.uid, c.hostID)
	if err != nil || subject != destination {
		return protocol.Reply(protocol.ToolProtocol, r.Request.ID, nil, protocol.Fail("unauthorized", "Wrong tool route"))
	}
	platformNow, localNow := clockNow(), time.Now()
	isRelay := r.RelayHostID != ""
	if c.allowUnsigned {
		// 登录会话/Web host 模式：tools.req 仅平台能发布，验信封目的地/时效/身份，不做 HMAC。
		if isRelay {
			return protocol.Reply(protocol.ToolProtocol, r.Request.ID, nil, protocol.Fail("unsupported", "Session host cannot act as Nearby relay"))
		}
		err = protocol.NatsVerifyUnsigned(c.hostID, subject, r, platformNow)
	} else if isRelay {
		err = protocol.NatsRelayVerify(c.kTool, c.hostID, subject, r, platformNow)
	} else {
		err = protocol.NatsVerify(c.kTool, c.hostID, subject, r, platformNow)
	}
	if err != nil {
		return protocol.Reply(protocol.ToolProtocol, r.Request.ID, nil, err)
	}
	if r.Caller != c.uid {
		return protocol.Reply(protocol.ToolProtocol, r.Request.ID, nil, protocol.Fail("permission_denied", "Caller does not own this device"))
	}
	deadline := localNow.Add(time.UnixMilli(r.Deadline).Sub(platformNow))
	if !c.replay.checkAndMark("tools:"+r.Nonce, deadline) {
		return protocol.Reply(protocol.ToolProtocol, r.Request.ID, nil, protocol.Fail("unauthorized", "Duplicate nonce"))
	}
	// Origin 是会话归属的签名元数据；GrantApproved 是服务端审批事实。
	caller := protocol.Caller{Subject: r.Caller, ConnectionID: "nats:" + r.Caller, Origin: r.Origin, AgentID: r.AgentID, Scope: r.Scope, GrantApproved: r.GrantApproved, ExpiresAt: localNow.Add(time.UnixMilli(r.AuthorizationUntil).Sub(platformNow))}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if isRelay {
		relay := c.options().NearbyRelay
		if relay == nil {
			return protocol.Reply(protocol.ToolProtocol, r.Request.ID, nil,
				protocol.Fail("unsupported", "Nearby relay is not configured on the parent device"))
		}
		return relay.HandleNearbyNATS(ctx, r)
	}
	return c.dispatch(ctx, caller, r.Request)
}

// HandleTool 是 RTC 普通请求入口（与 NATS 同一分发实现）。
func (c *Client) HandleTool(ctx context.Context, caller protocol.Caller, r protocol.Request) protocol.Response {
	return c.dispatch(ctx, caller, r)
}

func (c *Client) cancelExec(caller protocol.Caller, cancelID string) (any, error) {
	// 唯一运行记录表：前台与 bg 同一记录（bg 置 killed 终态）。
	// 归属不匹配或已终结等同不存在。
	engine, err := c.engine()
	if err != nil {
		return nil, protocol.Fail("internal", "exec: engine: "+err.Error())
	}
	if err := engine.Tasks.CancelByRequest(cancelID, caller.Subject, caller.Origin); err != nil {
		if errors.Is(err, execution.ErrNoRun) {
			return nil, protocol.Fail("not_found", "No active execution")
		}
		return nil, err
	}
	return map[string]bool{"cancel_requested": true}, nil
}
