package gui

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestHostStreamSendBackpressureClosesStreamAndRejectsLaterChunks(t *testing.T) {
	prevTimeout := hostStreamSendTimeout
	hostStreamSendTimeout = 20 * time.Millisecond
	t.Cleanup(func() { hostStreamSendTimeout = prevTimeout })

	h := &Host{toolStreams: newHostToolStreamTable()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handle := &hostStreamHandle{ctx: ctx, cancel: cancel, input: make(chan []byte, 1)}
	handle.input <- []byte("seed") // 塞满缓冲模拟消费端停滞
	h.toolStreams.put("st_full", handle)

	raw, err := json.Marshal(map[string]any{"id": "st_full", "data": []byte("chunk1")})
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.hostStreamSend(raw)
	if err != nil {
		t.Fatal(err)
	}
	if res["ok"] != false {
		t.Fatalf("backpressure send ok = %v, want false", res["ok"])
	}
	if msg, _ := res["error"].(string); msg == "" {
		t.Fatalf("backpressure failure must include error message, got %v", res)
	}
	if ctx.Err() == nil {
		t.Fatal("backpressure timeout must cancel stream ctx")
	}
	if h.toolStreams.get("st_full") != nil {
		t.Fatal("backpressure-closed stream must be removed from table")
	}

	// 后续 chunk 不得写进已关闭流的底层通道。
	raw2, _ := json.Marshal(map[string]any{"id": "st_full", "data": []byte("chunk2")})
	res2, err := h.hostStreamSend(raw2)
	if err != nil {
		t.Fatal(err)
	}
	if res2["ok"] != false {
		t.Fatal("subsequent chunk after backpressure close must report ok=false")
	}
	if len(handle.input) != 1 {
		t.Fatalf("closed stream input len = %d, want only original seed (no hollow chunks)", len(handle.input))
	}
}

func TestHostStreamSendOversizeClosesAndRemovesStream(t *testing.T) {
	h := &Host{toolStreams: newHostToolStreamTable()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handle := &hostStreamHandle{ctx: ctx, cancel: cancel, input: make(chan []byte, 8)}
	h.toolStreams.put("st_big", handle)

	raw, _ := json.Marshal(map[string]any{"id": "st_big", "data": make([]byte, 65537)})
	res, err := h.hostStreamSend(raw)
	if err != nil {
		t.Fatal(err)
	}
	if res["ok"] != false || res["error"] == nil {
		t.Fatalf("oversize send response = %v, want ok=false with error", res)
	}
	if ctx.Err() == nil || h.toolStreams.get("st_big") != nil {
		t.Fatal("oversize chunk must close ctx and remove stream from table")
	}
}
