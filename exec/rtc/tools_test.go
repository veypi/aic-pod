package rtc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/veypi/aic-pod/core/protocol"
)

type legacyBackend struct {
	calls atomic.Int32
}

func (b *legacyBackend) HandleTool(ctx context.Context, c protocol.Caller, r protocol.Request) protocol.Response {
	if strings.HasPrefix(r.Exec.Script, "large-") {
		return protocol.Reply(r.Protocol, r.ID, &protocol.Output{Content: strings.Repeat(r.Exec.Script, 400000)}, nil)
	}
	if r.Exec.Script == "oversized" {
		return protocol.Reply(r.Protocol, r.ID, &protocol.Output{Content: strings.Repeat("x", protocol.RtcToolResponseLimit), Attrs: map[string]string{
			"action": "exec", "exit_code": "0", "output": "/logs/stdout", "error_output": "/logs/stderr",
		}}, nil)
	}
	return protocol.Reply(r.Protocol, r.ID, map[string]any{"native": r.Action, "approved": c.GrantApproved, "script": r.Exec.Script, "calls": b.calls.Add(1)}, nil)
}
func (b *legacyBackend) DisconnectTools(protocol.Caller) {}

func TestRTCToolsChannelProtocolAndBinaryFrames(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	backend := &legacyBackend{}
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	dc, err := pc.CreateDataChannel(protocol.RtcChannel, nil)
	if err != nil {
		t.Fatal(err)
	}
	if protocol.RtcChannel != "aic_rtc/1" {
		t.Fatalf("unexpected RTC label %q", protocol.RtcChannel)
	}
	opened := make(chan struct{})
	dc.OnOpen(func() { close(opened) })
	responses := make(chan json.RawMessage, 8)
	var toolResponse []byte
	var toolOffset int
	var toolChunks atomic.Int32
	dc.OnMessage(func(m webrtc.DataChannelMessage) {
		if m.IsString {
			responses <- append(json.RawMessage(nil), m.Data...)
			return
		}
		toolChunks.Add(1)
		data := m.Data
		if toolResponse == nil {
			if len(data) < 4 {
				t.Error("missing tool response header")
				return
			}
			size := int(binary.BigEndian.Uint32(data[:4]))
			toolResponse = make([]byte, size)
			toolOffset = 0
			data = data[4:]
		}
		toolOffset += copy(toolResponse[toolOffset:], data)
		if toolOffset == len(toolResponse) {
			responses <- toolResponse
			toolResponse = nil
		}
	})
	var signalMu sync.Mutex
	var candidates []webrtc.ICECandidateInit
	remote := false
	service, err := New(Config{HostID: "host_1", UserID: "owner", TicketPublicKey: priv.Public().(ed25519.PublicKey), Dispatch: backend.HandleTool, Disconnect: backend.DisconnectTools, Send: func(sig *protocol.RtcSignal) {
		signalMu.Lock()
		defer signalMu.Unlock()
		if sig.Kind == protocol.RtcAnswer {
			if e := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sig.SDP}); e != nil {
				t.Error(e)
			}
			remote = true
			for _, c := range candidates {
				_ = pc.AddICECandidate(c)
			}
			candidates = nil
		}
		if sig.Kind == protocol.RtcCandidate {
			var c webrtc.ICECandidateInit
			_ = json.Unmarshal([]byte(sig.Candidate), &c)
			if remote {
				_ = pc.AddICECandidate(c)
			} else {
				candidates = append(candidates, c)
			}
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		t.Fatal("ICE timeout")
	}
	fp, err := localFingerprint(pc.LocalDescription().SDP)
	if err != nil {
		t.Fatal(err)
	}
	service.HandleSignal(&protocol.RtcSignal{From: "caller_host", To: "host_1", PC: "pc_tools", Kind: protocol.RtcOffer, SDP: pc.LocalDescription().SDP})
	select {
	case <-opened:
	case <-time.After(10 * time.Second):
		t.Fatal("channel timeout")
	}
	exchange := func(value any) map[string]any {
		raw, _ := json.Marshal(value)
		if err := dc.SendText(string(raw)); err != nil {
			t.Fatal(err)
		}
		select {
		case data := <-responses:
			var r map[string]any
			if err := json.Unmarshal(data, &r); err != nil {
				t.Fatal(err)
			}
			return r
		case <-time.After(5 * time.Second):
			t.Fatal("response timeout")
			return nil
		}
	}
	// 云端 NATS 的 ToolProtocol 在 WebRTC aic_rtc/1 上必须被拒绝（连接关闭）。
	ticket, err := protocol.SignRtcTicket(priv, protocol.RtcTicket{HostID: "host_1", CallerHostID: "caller_host", UserID: "owner", PCID: "pc_tools", Fingerprint: fp}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	openedAuth := exchange(protocol.RtcRequest{ID: "auth1", Auth: "open", Ticket: ticket})
	if openedAuth["error"] != nil {
		t.Fatal(openedAuth)
	}
	for _, approved := range []bool{true, false} {
		r := exchange(protocol.RtcRequest{Tool: &protocol.Request{Protocol: protocol.RtcToolProtocol, ID: protocol.NewID("n"), Action: protocol.ActionExec, Exec: &protocol.ExecPayload{Script: "pwd"}}, GrantApproved: approved})
		value, ok := r["result"].(map[string]any)
		if !ok || value["native"] != "exec" || value["approved"] != approved {
			t.Fatalf("native route failed: %+v", r)
		}
	}
	// 大响应二进制分块重组
	raw, _ := json.Marshal(protocol.RtcRequest{Tool: &protocol.Request{Protocol: protocol.RtcToolProtocol, ID: "large-x", Action: protocol.ActionExec, Exec: &protocol.ExecPayload{Script: "large-a"}}})
	if err := dc.SendText(string(raw)); err != nil {
		t.Fatal(err)
	}
	select {
	case chunk := <-responses:
		var resp struct {
			ID string `json:"request_id"`
		}
		if err := json.Unmarshal(chunk, &resp); err != nil || resp.ID != "large-x" {
			t.Fatalf("bad binary reassembly: %v %q", err, string(chunk[:min(80, len(chunk))]))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("large response timeout")
	}
	if toolChunks.Load() == 0 {
		t.Fatal("expected binary chunks")
	}
}
