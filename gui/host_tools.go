package gui

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/core/protocol"
	"github.com/veypi/aic-pod/exec/host"
)

// 桌面壳 WebView 的原生 host 调用桥：界面只调这里，不感知本机直执还是 WebRTC。
//   - exec 统一交给本机 Go Client.CallHost（自调本地 HandleTool，远端自动走 aic_rtc/1）；
//   - stream 统一交给 Client.OpenHostStream（自调直连本机 loopback TCP，远端走 WebRTC 流通道），
//     字节经 MyGo 定向事件 host.stream 推回发起页面，不经任何 HTTP proxy，也不监听任何端口。

var hostStreamEvent = mygo.NewEvent[hostStreamPayload]("host.stream")

type hostStreamPayload struct {
	ID    string `json:"id"`
	Data  []byte `json:"data,omitempty"`
	Done  bool   `json:"done,omitempty"`
	Error string `json:"error,omitempty"`
}

type hostStreamHandle struct {
	ctx    context.Context
	cancel context.CancelFunc
	input  chan []byte
}

// close 只取消 ctx，不关闭 input：发送方 select ctx.Done 退出，读侧（relay / RTC OpenStream）也随 ctx 退出。
func (s *hostStreamHandle) close() {
	s.cancel()
}

// hostStreamSendTimeout 是消费端停滞时的上行背压上限：超时返回 false，绝不无限期挂住桥调用。
var hostStreamSendTimeout = 2 * time.Second

func (s *hostStreamHandle) send(data []byte) bool {
	timer := time.NewTimer(hostStreamSendTimeout)
	defer timer.Stop()
	select {
	case s.input <- data:
		return true
	case <-s.ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}

type hostToolStreamTable struct {
	mu      sync.Mutex
	streams map[string]*hostStreamHandle
}

func newHostToolStreamTable() *hostToolStreamTable {
	return &hostToolStreamTable{streams: map[string]*hostStreamHandle{}}
}

func (t *hostToolStreamTable) get(id string) *hostStreamHandle {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.streams[id]
}

func (t *hostToolStreamTable) remove(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.streams, id)
}

func (t *hostToolStreamTable) put(id string, h *hostStreamHandle) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.streams[id] = h
}

type hostExecParams struct {
	Target    string `json:"target"`
	Script    string `json:"script"`
	Workdir   string `json:"workdir,omitempty"`
	Stdin     string `json:"stdin,omitempty"`
	TimeoutMS int64  `json:"timeout_ms,omitempty"`
}

// hostToolExec 由 Host.Call("host_tool_exec") 调用：返回 {result} 或 {fault}，由页面侧组装 execCall 语义。
const hostToolMaxTimeoutMS int64 = 1800000 // 30min

func clampHostToolTimeout(timeoutMS int64) int64 {
	if timeoutMS <= 0 {
		return 30000
	}
	if timeoutMS > hostToolMaxTimeoutMS {
		return hostToolMaxTimeoutMS
	}
	return timeoutMS
}

func hostToolExec(target string, params hostExecParams) (map[string]any, error) {
	client := host.CurrentClient()
	if client == nil {
		return map[string]any{"fault": protocol.Fail("unavailable", "本机 Host 尚未连接（请先登录并确认本机已上线）")}, nil
	}
	timeoutMS := clampHostToolTimeout(params.TimeoutMS)
	waitMS := timeoutMS
	req := protocol.Request{
		Protocol:  protocol.ToolProtocol,
		ID:        protocol.NewID("r_"),
		Action:    protocol.ActionExec,
		TimeoutMS: timeoutMS,
		Exec: &protocol.ExecPayload{
			Script:  params.Script,
			Workdir: params.Workdir,
			Stdin:   params.Stdin,
			WaitMS:  waitMS,
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMS+10000)*time.Millisecond)
	defer cancel()
	resp, err := client.CallHost(ctx, target, req)
	if err != nil {
		return map[string]any{"fault": protocol.AsFault(err)}, nil
	}
	if resp.Error != nil {
		return map[string]any{"fault": resp.Error}, nil
	}
	return map[string]any{"result": resp.Result}, nil
}

type hostFSParams struct {
	Target    string         `json:"target"`
	Method    string         `json:"method"`
	Args      map[string]any `json:"args"`
	TimeoutMS int64          `json:"timeout_ms,omitempty"`
}

// hostFSCall 由 Host.Call("host_fs_call") 调用：走统一 Client.CallHost 的 typed fs 方法
// （本机目标本地 HandleTool，远端走 aic_rtc/1），页面不感知传输。
func hostFSCall(p hostFSParams) (map[string]any, error) {
	client := host.CurrentClient()
	if client == nil {
		return map[string]any{"fault": protocol.Fail("unavailable", "本机 Host 尚未连接（请先登录并确认本机已上线）")}, nil
	}
	if p.Method == "" || p.Method == "text" {
		return map[string]any{"fault": protocol.Fail("invalid_argument", "host_fs_call requires a typed fs method")}, nil
	}
	if p.Args == nil {
		p.Args = map[string]any{}
	}
	rawArgs, err := json.Marshal(p.Args)
	if err != nil {
		return map[string]any{"fault": protocol.AsFault(err)}, nil
	}
	timeoutMS := clampHostToolTimeout(p.TimeoutMS)
	req := protocol.Request{
		Protocol:  protocol.ToolProtocol,
		ID:        protocol.NewID("r_"),
		Action:    protocol.ActionFS,
		TimeoutMS: timeoutMS,
		FS:        &protocol.FSInvocation{Method: p.Method, Args: rawArgs},
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMS+10000)*time.Millisecond)
	defer cancel()
	resp, err := client.CallHost(ctx, p.Target, req)
	if err != nil {
		return map[string]any{"fault": protocol.AsFault(err)}, nil
	}
	if resp.Error != nil {
		return map[string]any{"fault": resp.Error}, nil
	}
	return map[string]any{"result": resp.Result}, nil
}

func (h *Host) hostStreamOpen(params json.RawMessage) (map[string]any, error) {
	var p struct {
		Target  string `json:"target"`
		Command string `json:"command"`
		Name    string `json:"name"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if p.Command == "" || p.Name == "" {
		return nil, errors.New("command and stream name are required")
	}
	client := host.CurrentClient()
	if client == nil {
		return map[string]any{"fault": protocol.Fail("unavailable", "本机 Host 尚未连接")}, nil
	}
	win := h.window()
	if win == nil || win.Page() == nil {
		return nil, errors.New("workspace window is not ready")
	}
	page := win.Page()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	input := make(chan []byte, 256)
	handle := &hostStreamHandle{ctx: ctx, cancel: cancel, input: input}
	id := protocol.NewID("st_")
	if h.toolStreams == nil {
		h.toolStreams = newHostToolStreamTable()
	}
	h.toolStreams.put(id, handle)

	emit := func(payload hostStreamPayload) {
		payload.ID = id
		_ = hostStreamEvent.EmitPage(page, payload)
	}
	go func() {
		defer func() {
			handle.close()
			h.toolStreams.remove(id)
		}()
		err := client.OpenHostStream(ctx, p.Target, p.Command, p.Name, input, func(raw []byte) error {
			if len(raw) == 0 {
				return nil
			}
			cp := append([]byte(nil), raw...)
			emit(hostStreamPayload{Data: cp})
			return nil
		})
		msg := ""
		if err != nil && ctx.Err() == nil {
			msg = protocol.AsFault(err).Message
		}
		emit(hostStreamPayload{Done: true, Error: msg})
	}()

	return map[string]any{"id": id}, nil
}

func (h *Host) hostStreamSend(params json.RawMessage) (map[string]any, error) {
	var p struct {
		ID   string `json:"id"`
		Data []byte `json:"data"` // JSON 标准 base64 自动解码
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if h.toolStreams == nil || len(p.Data) == 0 {
		return map[string]any{"ok": false}, nil
	}
	handle := h.toolStreams.get(p.ID)
	if handle == nil {
		return map[string]any{"ok": false}, nil
	}
	if len(p.Data) > 65536 {
		handle.close()
		h.toolStreams.remove(p.ID)
		return map[string]any{"ok": false, "error": "host stream chunk exceeds 64KiB limit; stream closed"}, nil
	}
	if handle.send(append([]byte(nil), p.Data...)) {
		return map[string]any{"ok": true}, nil
	}
	// 发送失败（背压超时或流已关闭）必须立即关闭流：取消 ctx 让 OpenHostStream
	// 退出并通知对端 close/done，同时从表中摘除，保证前端后续 chunk 不会写进半截流。
	alreadyClosed := handle.ctx.Err() != nil
	handle.close()
	h.toolStreams.remove(p.ID)
	msg := "host stream backpressure timeout; stream closed"
	if alreadyClosed {
		msg = "host stream already closed"
	}
	return map[string]any{"ok": false, "error": msg}, nil
}

func (h *Host) hostStreamClose(params json.RawMessage) (map[string]any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if h.toolStreams != nil {
		if handle := h.toolStreams.get(p.ID); handle != nil {
			handle.close()
		}
		h.toolStreams.remove(p.ID)
	}
	return map[string]any{"ok": true}, nil
}
