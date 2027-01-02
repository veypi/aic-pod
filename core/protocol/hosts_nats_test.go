package protocol

import (
	"testing"
	"time"
)

func execReq() Request {
	return Request{Protocol: ToolProtocol, ID: "req", Action: ActionExec, Exec: &ExecPayload{Script: "echo hello"}}
}

// 签名覆盖完整请求（含 grant_approved 标记与脚本正文）——
// 篡改任一字段验签必失败（签名信封见 protocol/sign.go）。
func TestSignatureBindsEveryExecutionField(t *testing.T) {
	subject, _ := HostToolReqSubject("u1", "h1")
	r := NatsRequest{HostID: "h1", Subject: subject, Caller: "u1", Nonce: "nonce", Deadline: time.Now().Add(time.Minute).UnixMilli(), AuthorizationUntil: time.Now().Add(2 * time.Minute).UnixMilli(), Request: execReq()}
	NatsSign("secret", &r)
	if err := NatsVerify("secret", "h1", subject, r, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*NatsRequest){
		func(r *NatsRequest) { r.Scope = "fs" },
		func(r *NatsRequest) { r.AuthorizationUntil += 1 },
		func(r *NatsRequest) { r.Caller = "u2" },
		func(r *NatsRequest) { r.Origin = "another" },
		func(r *NatsRequest) { r.AgentID = "agent_evil" },
		func(r *NatsRequest) { r.GrantApproved = true }, // 篡改审批标记必须验签失败
		func(r *NatsRequest) { r.Request.Protocol = "wrong" },
		func(r *NatsRequest) { r.Subject += ".other" },
		func(r *NatsRequest) { r.Request.Exec = &ExecPayload{Script: "echo altered"} },
	} {
		copy := r
		change(&copy)
		if NatsVerify("secret", "h1", subject, copy, time.Now()) == nil {
			t.Fatal("tampering accepted")
		}
	}
	// grant_approved 合法置位（服务端审批后签发）可验签通过
	r.GrantApproved = true
	NatsSign("secret", &r)
	if err := NatsVerify("secret", "h1", subject, r, time.Now()); err != nil {
		t.Fatal("signed grant_approved request rejected:", err)
	}
}

// 对时校准误差容差：零容差时「设备校准时间略慢于平台」会把整段会话的请求全部
// 拒掉；Deadline 上限也需覆盖平台工具请求最长等待（10min）而非 5min。
func TestVerifyClockSlackToleratesCalibrationError(t *testing.T) {
	subject, _ := HostToolReqSubject("u1", "h1")
	base := time.Now()
	mk := func(deadline, authorization time.Time) NatsRequest {
		r := NatsRequest{HostID: "h1", Subject: subject, Caller: "u1", Nonce: "nonce", Deadline: deadline.UnixMilli(), AuthorizationUntil: authorization.UnixMilli(), Request: execReq()}
		NatsSign("secret", &r)
		return r
	}
	// 误差负侧：平台零余量签发 now+30min，设备校准时间慢 1min（零容差会全拒）。
	r := mk(base.Add(time.Minute), base.Add(30*time.Minute))
	if err := NatsVerify("secret", "h1", subject, r, base.Add(-time.Minute)); err != nil {
		t.Fatal("clock slack (authorization) rejected: ", err)
	}
	// 误差正侧：Deadline 已过 1min，容差内仍接受。
	r = mk(base, base.Add(30*time.Minute))
	if err := NatsVerify("secret", "h1", subject, r, base.Add(time.Minute)); err != nil {
		t.Fatal("clock slack (deadline) rejected: ", err)
	}
	// 长等待：平台 timeout 上限 10min（Deadline=now+timeout），5min 上限时代必然被拒。
	r = mk(base.Add(8*time.Minute), base.Add(30*time.Minute))
	if err := NatsVerify("secret", "h1", subject, r, base); err != nil {
		t.Fatal("long deadline rejected: ", err)
	}
	// 超窗仍拒：授权 40min、Deadline 20min 均超界。
	r = mk(base.Add(20*time.Minute), base.Add(40*time.Minute))
	if err := NatsVerify("secret", "h1", subject, r, base); err == nil {
		t.Fatal("oversized validity windows accepted")
	}
}

// Caller 必须与签名 subject 目的地中的 uid 一致：执行归属统一从
// caller.Subject 派生，信封 Caller 不能与服务端路由归属脱节（重新签名
// 也必须拒绝）。
func TestVerifyCallerMustMatchSubjectUID(t *testing.T) {
	subject, _ := HostToolReqSubject("u1", "h1")
	r := NatsRequest{HostID: "h1", Subject: subject, Caller: "u1", Nonce: "nonce", Deadline: time.Now().Add(time.Minute).UnixMilli(), AuthorizationUntil: time.Now().Add(2 * time.Minute).UnixMilli(), Request: execReq()}
	NatsSign("secret", &r)
	if err := NatsVerify("secret", "h1", subject, r, time.Now()); err != nil {
		t.Fatal(err)
	}
	// 同一 subject、另一 Caller——即使信封自洽签名也拒绝。
	r.Caller = "u2"
	NatsSign("secret", &r)
	if err := NatsVerify("secret", "h1", subject, r, time.Now()); err == nil {
		t.Fatal("caller mismatched with subject uid accepted")
	}
}

func TestRequestRejectsMCPAction(t *testing.T) {
	subject, _ := HostToolReqSubject("u1", "h1")
	r := NatsRequest{HostID: "h1", Subject: subject, Caller: "u1", Nonce: "n", Deadline: time.Now().Add(time.Minute).UnixMilli(), AuthorizationUntil: time.Now().Add(2 * time.Minute).UnixMilli(), Request: execReq()}
	r.Request.Action = "mcp"
	NatsSign("key", &r)
	if NatsVerify("key", "h1", subject, r, time.Now()) == nil {
		t.Fatal("MCP entered native tool route")
	}
}

func TestNatsVerifyUnsignedEnvelopeChecks(t *testing.T) {
	subject, _ := HostToolReqSubject("u1", "web_0123456789abcdef0123456789abcdef")
	r := NatsRequest{
		HostID: "web_0123456789abcdef0123456789abcdef", Subject: subject, Caller: "u1", Origin: "s1",
		Nonce: "n", Deadline: time.Now().Add(time.Minute).UnixMilli(),
		AuthorizationUntil: time.Now().Add(2 * time.Minute).UnixMilli(), Request: execReq(),
	}
	if err := NatsVerifyUnsigned(r.HostID, subject, r, time.Now()); err != nil {
		t.Fatalf("valid unsigned envelope rejected: %v", err)
	}
	// 拒绝非空 signature（防伪冒或模式混淆）。
	r.Signature = "unexpected"
	if err := NatsVerifyUnsigned(r.HostID, subject, r, time.Now()); err == nil {
		t.Fatal("unexpected signature accepted on unsigned channel")
	}
	r.Signature = ""
	// 篡改目的地/uid 关联仍拒绝。
	r.Caller = "u2"
	if err := NatsVerifyUnsigned(r.HostID, subject, r, time.Now()); err == nil {
		t.Fatal("caller mismatch accepted on unsigned channel")
	}
}
