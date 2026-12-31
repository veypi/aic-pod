package rtc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
)

// 两个真实 Service 通过内存信令总线互通，验证 host ↔ host OpenTools（offerer）↔ Service（answerer）
// 在 aic_rtc/1 上的完整握手、Ed25519 票据、工具往返、取消与续租。
func TestHostToHostDialAndRequest(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub := priv.Public().(ed25519.PublicKey)

	var calls atomic.Int32
	// 内存信令路由：按 sig.To 分发给对应 Service（模拟各客户端向目标 rtc.in 主题投递）。
	targets := map[string]*Service{}
	var busMu sync.Mutex
	route := func(sig *protocol.RtcSignal) {
		cp := *sig
		go func() {
			busMu.Lock()
			dst := targets[cp.To]
			busMu.Unlock()
			if dst != nil {
				dst.HandleSignal(&cp)
			}
		}()
	}

	srvB, err := New(Config{
		HostID: "host_B", UserID: "owner", TicketPublicKey: pub,
		Dispatch: func(ctx context.Context, c protocol.Caller, r protocol.Request) protocol.Response {
			if r.Action == protocol.ActionCancel {
				return protocol.Reply(r.Protocol, r.ID, map[string]bool{"cancelled": true}, nil)
			}
			calls.Add(1)
			return protocol.Reply(r.Protocol, r.ID, &protocol.Output{Content: "B:" + r.Exec.Script, Attrs: map[string]string{"origin": c.Origin}}, nil)
		},
		Disconnect: func(protocol.Caller) {},
		Send:       route,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srvB.Close()

	srvA, err := New(Config{
		HostID: "host_A", UserID: "owner", TicketPublicKey: pub,
		Dispatch: func(ctx context.Context, c protocol.Caller, r protocol.Request) protocol.Response {
			return protocol.Response{}
		},
		Disconnect: func(protocol.Caller) {},
		Send:       route,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srvA.Close()

	busMu.Lock()
	targets["host_A"] = srvA
	targets["host_B"] = srvB
	busMu.Unlock()

	renewed := atomic.Int32{}
	conn, err := srvA.OpenTools(context.Background(), DialOptions{
		TargetHostID: "host_B",
		SessionID:    "sess_child",
		GetTicket: func(ctx context.Context, pcID, fp, connID string) (string, error) {
			if connID != "" {
				renewed.Add(1)
			}
			return protocol.SignRtcTicket(priv, protocol.RtcTicket{
				HostID: "host_B", CallerHostID: "host_A", UserID: "owner",
				PCID: pcID, Fingerprint: fp, ConnectionID: connID, SessionID: "sess_child",
			}, time.Now())
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := conn.Request(ctx, protocol.Request{ID: protocol.NewID("r_"), Action: protocol.ActionExec, Exec: &protocol.ExecPayload{Script: "hello"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Error != nil || resp.Result == nil {
		t.Fatalf("unexpected fault: %+v", resp)
	}
	// 再发一次，验证连接可复用
	resp2, err := conn.Request(ctx, protocol.Request{ID: protocol.NewID("r_"), Action: protocol.ActionExec, Exec: &protocol.ExecPayload{Script: "second"}}, false)
	if err != nil || resp2.Error != nil {
		t.Fatalf("second call failed: %v %+v", err, resp2)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 remote executions, got %d", calls.Load())
	}
	// 主动续租一次
	if err := conn.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if renewed.Load() != 1 {
		t.Fatalf("expected 1 renewal ticket fetch, got %d", renewed.Load())
	}
	// 取消请求分发
	cancelResp, err := conn.Request(ctx, protocol.Request{ID: protocol.NewID("r_"), Action: protocol.ActionCancel, CancelID: "some_req"}, false)
	if err != nil || cancelResp.Error != nil {
		t.Fatalf("cancel failed: %v %+v", err, cancelResp)
	}
}
