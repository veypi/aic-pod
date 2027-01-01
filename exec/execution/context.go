package execution

import (
	"context"
	"time"
)

// netSessionKey 把会话键经 ctx 传给 NetClient（规则表 per-session 快照，
// cloud 多用户进程不可用进程级并集——跨用户泄漏授权）。
type netSessionKey struct{}

type agentKey struct{}

// ownerKey 把任务归属（用户身份）经 ctx 透传。
type ownerKey struct{}

// grantApprovedKey 携带服务端确认过的 grant 审批事实（可信上下文；
// 不进入 argv/env——脚本不可修改）。
type grantApprovedKey struct{}

// noSandboxKey 携带本次执行的免沙箱选项（可信上下文）。
type noSandboxKey struct{}

// waitBudgetKey 携带前台等待截止（bg wait 的共享预算源）。
type waitBudgetKey struct{}

// execRunKey 携带本次执行的运行记录（bg wait 禁止等待自身用）。
type execRunKey struct{}

// OwnerFromContext 取 Exec 注入的任务归属（无注入 = 空串匿名共池）。
func OwnerFromContext(ctx context.Context) string {
	o, _ := ctx.Value(ownerKey{}).(string)
	return o
}

// SessionFromContext 取 Exec 注入的会话键（NetClient 规则表快照源用；
// 无注入 = 空串——快照退化为无 temp 行的基表）。
func SessionFromContext(ctx context.Context) string {
	sid, _ := ctx.Value(netSessionKey{}).(string)
	return sid
}

// AgentFromContext 返回平台注入的 Agent id（无注入 = 空串），只取自认证信封与 ExecRequest。
func AgentFromContext(ctx context.Context) string {
	id, _ := ctx.Value(agentKey{}).(string)
	return id
}

// GrantApprovedFromContext 取本次执行的 grant 审批事实（默认 false）。
func GrantApprovedFromContext(ctx context.Context) bool {
	v, _ := ctx.Value(grantApprovedKey{}).(bool)
	return v
}

// WithIdentity 注入任务归属与平台审批事实：引擎按 ExecRequest 调用（engine.go），
// 跨包测试走同一入口，不各造 key。owner 空串 = 非平台来源（本机 owner，免审批）。
func WithIdentity(ctx context.Context, owner string, grantApproved bool) context.Context {
	ctx = context.WithValue(ctx, ownerKey{}, owner)
	return context.WithValue(ctx, grantApprovedKey{}, grantApproved)
}

// NoSandboxFromContext 取本次执行的免沙箱选项（默认 false）。
func NoSandboxFromContext(ctx context.Context) bool {
	v, _ := ctx.Value(noSandboxKey{}).(bool)
	return v
}

// WaitBudgetRemaining 取剩余前台等待预算（bg wait 用）：
// 返回 min(剩余预算减 1 秒) 与 ok；无预算（后台执行/未注入）或预算耗尽
// 时 ok=false——此时 wait 只查询不阻塞。
func WaitBudgetRemaining(ctx context.Context) (time.Duration, bool) {
	deadline, ok := ctx.Value(waitBudgetKey{}).(time.Time)
	if !ok {
		return 0, false
	}
	remain := time.Until(deadline) - time.Second
	if remain <= 0 {
		return 0, false
	}
	return remain, true
}

// runFromContext 取本次执行的运行记录（bg wait 禁止等待自身用）。
func runFromContext(ctx context.Context) *Run {
	r, _ := ctx.Value(execRunKey{}).(*Run)
	return r
}

// CurrentRunID 取本次执行的 bg 编号（未转后台为空）。
func CurrentRunID(ctx context.Context) string {
	if r := runFromContext(ctx); r != nil {
		return r.BGID()
	}
	return ""
}
