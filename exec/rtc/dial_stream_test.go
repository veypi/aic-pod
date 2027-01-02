package rtc

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"sync"
	"testing"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
)

// 验证外呼 ToolConn.OpenStream 与应答侧 streamChannel 的帧格式严格对称：
// 上行原样字节到达 relay 的 input；下行 [4B len][payload] 跨 16KiB SCTP 分片重组为完整消息逐条回调。
func TestToolConnOpenStreamEndToEnd(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub := priv.Public().(ed25519.PublicKey)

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

	bigPayload := make([]byte, 40*1024)
	for i := range bigPayload {
		bigPayload[i] = byte(i % 251)
	}

	upstreamCh := make(chan []byte, 4)
	relay := func(ctx context.Context, caller protocol.Caller, input <-chan []byte, send func([]byte) error) error {
		// 等客户端触发包，验证上行原始字节不带额外头
		trigger, ok := <-input
		if !ok {
			return nil
		}
		upstreamCh <- trigger
		for _, msg := range [][]byte{[]byte("hello-frame"), bigPayload, []byte("tail")} {
			if err := send(msg); err != nil {
				return err
			}
		}
		<-ctx.Done()
		return nil
	}

	srvB, err := New(Config{
		HostID: "host_B", UserID: "owner", TicketPublicKey: pub,
		Dispatch: func(ctx context.Context, c protocol.Caller, r protocol.Request) protocol.Response {
			return protocol.Response{}
		},
		Streams: func(label string) (StreamRelay, bool) {
			if label != "echo:view" {
				return nil, false
			}
			return relay, true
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

	conn, err := srvA.OpenTools(context.Background(), DialOptions{
		TargetHostID: "host_B",
		GetTicket: func(ctx context.Context, pcID, fp, connID string) (string, error) {
			return protocol.SignRtcTicket(priv, protocol.RtcTicket{
				HostID: "host_B", CallerHostID: "host_A", UserID: "owner",
				PCID: pcID, Fingerprint: fp, ConnectionID: connID,
			}, time.Now())
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	input := make(chan []byte, 4)
	got := make(chan []byte, 8)
	errCh := make(chan error, 1)
	go func() {
		errCh <- conn.OpenStream(ctx, "echo:view", input, func(b []byte) error {
			got <- b
			return nil
		})
	}()

	input <- []byte("raw-upstream")
	wantUp := <-upstreamCh
	if string(wantUp) != "raw-upstream" {
		t.Fatalf("upstream bytes altered: %q", wantUp)
	}

	want := [][]byte{[]byte("hello-frame"), bigPayload, []byte("tail")}
	for i, w := range want {
		select {
		case b := <-got:
			if !bytes.Equal(b, w) {
				t.Fatalf("frame %d mismatch: got len=%d want len=%d", i, len(b), len(w))
			}
		case <-ctx.Done():
			t.Fatalf("timeout waiting frame %d", i)
		}
	}

	// 关闭 input 即结束本地写入并终止整条流
	close(input)
	select {
	case <-errCh:
	case <-time.After(5 * time.Second):
		t.Fatal("OpenStream did not exit after input close")
	}
}
