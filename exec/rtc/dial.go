package rtc

// host ↔ host 主动外呼（offerer）实现：创建 WebRTC peer、发起 SDP offer、在 aic_rtc/1
// DataChannel 上完成 Ed25519 票据 open/renew 认证并发送 protocol.Request 工具调用。
// 与被动应答侧共用 Service 的 UDP mux / ICE 配置与票据验签语义。

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/veypi/aic-pod/core/protocol"
)

// GetTicketFunc 向平台申请绑定本端 DTLS 指纹的票据：
// connectionID 为空表示初次 open 票据，非空表示该连接的续租票据。
// 与平台 HTTP 接口参数（pc_id / fingerprint / connection_id / session_id）一一对应。
type GetTicketFunc func(ctx context.Context, pcID, fingerprint, connectionID string) (string, error)

// DialOptions 主动外呼参数。
type DialOptions struct {
	TargetHostID string
	PCID         string // 可空（自动生成）
	SessionID    string // 可选：绑定到票据与对端 caller.Origin 的会话 id
	// GetTicket 必填：由宿主用自身凭据向平台拉取票据。
	GetTicket GetTicketFunc
}

type dialReply struct {
	data []byte
	err  error
}

// ToolConn 是一条已认证的外呼 WebRTC 工具连接（可复用发送多个并发 Request）。
type ToolConn struct {
	s          *Service
	id         string // pc id
	peerHostID string
	pc         *webrtc.PeerConnection
	dc         *webrtc.DataChannel
	ctx        context.Context
	cancel     context.CancelFunc

	sendMu sync.Mutex
	mu     sync.Mutex
	closed bool
	connID string
	fp     string
	get    GetTicketFunc
	opened chan struct{}

	pending map[string]chan dialReply
	recvBuf []byte
	recvLen int
}

var fingerprintLine = regexp.MustCompile(`(?m)^a=fingerprint:(sha-256 [^\r\n]+)`)

// localFingerprint 从本地 SDP 提取并规范化 sha-256 DTLS 指纹。
func localFingerprint(sdp string) (string, error) {
	m := fingerprintLine.FindStringSubmatch(sdp)
	if len(m) != 2 {
		return "", protocol.Fail("internal", "Missing DTLS fingerprint in SDP")
	}
	fp, err := protocol.NormalizeFingerprint(strings.TrimSpace(m[1]))
	if err != nil {
		return "", err
	}
	return fp, nil
}

// OpenTools 向远端 host 发起 WebRTC 连接、拉票并完成 open 认证后返回可复用的工具连接。
func (s *Service) OpenTools(ctx context.Context, opts DialOptions) (*ToolConn, error) {
	if !protocol.ValidID(opts.TargetHostID) || opts.TargetHostID == s.cfg.HostID {
		return nil, protocol.Fail("invalid_argument", "Invalid remote target host_id (must not be self)")
	}
	if opts.GetTicket == nil {
		return nil, protocol.Fail("invalid_argument", "Missing GetTicket callback")
	}
	pcID := opts.PCID
	if pcID == "" {
		pcID = protocol.NewID("pc_")
	}
	if !protocol.ValidID(pcID) {
		return nil, protocol.Fail("invalid_argument", "Invalid pc id")
	}
	s.mu.Lock()
	if s.closed || len(s.out) >= maxPeerConnections || s.out[pcID] != nil {
		s.mu.Unlock()
		return nil, protocol.Fail("overloaded", "Too many outbound WebRTC connections")
	}
	pc, err := s.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		s.mu.Unlock()
		return nil, protocol.Fail("unreachable", err.Error())
	}
	cctx, ccancel := context.WithCancel(context.Background())
	ordered := true
	dc, err := pc.CreateDataChannel(protocol.RtcChannel, &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		s.mu.Unlock()
		_ = pc.Close()
		ccancel()
		return nil, protocol.Fail("unreachable", err.Error())
	}
	t := &ToolConn{
		s: s, id: pcID, peerHostID: opts.TargetHostID, pc: pc, dc: dc, ctx: cctx, cancel: ccancel,
		opened: make(chan struct{}), pending: map[string]chan dialReply{}, get: opts.GetTicket,
	}
	s.out[pcID] = t
	s.mu.Unlock()

	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil {
			b, _ := json.Marshal(c.ToJSON())
			s.sendSignal(opts.TargetHostID, &protocol.RtcSignal{PC: t.id, Kind: protocol.RtcCandidate, Candidate: string(b)})
		}
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		if st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateClosed || st == webrtc.PeerConnectionStateDisconnected {
			t.close(true)
		}
	})
	dc.OnOpen(func() {
		close(t.opened)
	})
	dc.OnClose(func() { t.close(true) })
	dc.OnMessage(func(msg webrtc.DataChannelMessage) { t.onMessage(msg) })

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.close(false)
		return nil, err
	}
	if err = pc.SetLocalDescription(offer); err != nil {
		t.close(false)
		return nil, err
	}
	fp, err := localFingerprint(pc.LocalDescription().SDP)
	if err != nil {
		t.close(false)
		return nil, err
	}
	s.sendSignal(opts.TargetHostID, &protocol.RtcSignal{PC: t.id, Kind: protocol.RtcOffer, SDP: pc.LocalDescription().SDP})

	waitCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancelWait context.CancelFunc
		waitCtx, cancelWait = context.WithTimeout(ctx, 15*time.Second)
		defer cancelWait()
	}
	select {
	case <-t.opened:
	case <-waitCtx.Done():
		t.close(false)
		return nil, protocol.Fail("deadline_exceeded", "WebRTC data channel open timed out")
	case <-t.ctx.Done():
		return nil, protocol.Fail("unreachable", "WebRTC connection closed while opening")
	}

	ticket, err := opts.GetTicket(waitCtx, pcID, fp, "")
	if err != nil {
		t.close(false)
		return nil, err
	}
	// 票据 open 认证。
	authID := protocol.NewID("auth_")
	var ack struct {
		ConnectionID string `json:"connection_id"`
	}
	if err := t.authCall(waitCtx, authID, protocol.RtcRequest{ID: authID, Auth: "open", Ticket: ticket}, &ack); err != nil {
		t.close(false)
		return nil, err
	}
	t.mu.Lock()
	t.connID = ack.ConnectionID
	t.fp = fp
	t.mu.Unlock()

	go t.renewLoop()
	return t, nil
}

func (t *ToolConn) handleAnswer(sig *protocol.RtcSignal) {
	if t.pc.RemoteDescription() != nil {
		return // 非重协商场景忽略重复 answer
	}
	_ = t.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sig.SDP})
}

func (t *ToolConn) close(sendBye bool) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.mu.Unlock()
	if sendBye {
		t.s.sendSignal(t.peerHostID, &protocol.RtcSignal{PC: t.id, Kind: protocol.RtcBye})
	}
	t.cancel()
	_ = t.dc.Close()
	_ = t.pc.Close()
	t.s.mu.Lock()
	if t.s.out[t.id] == t {
		delete(t.s.out, t.id)
	}
	t.s.mu.Unlock()
}

// Close 主动关闭连接并通知对端 bye。
func (t *ToolConn) Close() error {
	t.close(true)
	return nil
}

// Closed 报告连接是否已关闭（供宿主侧出站连接池在复用缓存前校验）。
func (t *ToolConn) Closed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

// ConnectionID 返回本次连接的认证租约 connection_id。
func (t *ToolConn) ConnectionID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.connID
}

func (t *ToolConn) sendText(raw []byte) error {
	if len(raw) == 0 || len(raw) > protocol.MaxMessageBytes {
		return protocol.Fail("invalid_argument", "RTC request exceeds message limit")
	}
	t.sendMu.Lock()
	defer t.sendMu.Unlock()
	if t.dc.ReadyState() != webrtc.DataChannelStateOpen {
		return protocol.Fail("unreachable", "RTC channel is not open")
	}
	return t.dc.SendText(string(raw))
}

func (t *ToolConn) authCall(ctx context.Context, id string, frame protocol.RtcRequest, out any) error {
	ch := make(chan dialReply, 1)
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return protocol.Fail("unreachable", "Connection closed")
	}
	t.pending[id] = ch
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		delete(t.pending, id)
		t.mu.Unlock()
	}()
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if err = t.sendText(raw); err != nil {
		return err
	}
	select {
	case rep := <-ch:
		if rep.err != nil {
			return rep.err
		}
		if out != nil && len(rep.data) > 0 {
			if err := json.Unmarshal(rep.data, out); err != nil {
				return protocol.Fail("internal", "Invalid auth result payload")
			}
		}
		return nil
	case <-ctx.Done():
		return protocol.Fail("deadline_exceeded", "RTC auth call timed out")
	case <-t.ctx.Done():
		return protocol.Fail("unreachable", "Connection closed during auth")
	}
}

// Request 发送一个工具请求（exec/fs/cancel）并等待响应。
// RTC 直连不携带人工审批事实（GrantApproved 恒 false）。
func (t *ToolConn) Request(ctx context.Context, req protocol.Request) (*protocol.Response, error) {
	if req.ID == "" {
		req.ID = protocol.NewID("r_")
	}
	req.Protocol = protocol.RtcToolProtocol
	frame := protocol.RtcRequest{Tool: &req}
	if err := frame.Validate(); err != nil {
		return nil, err
	}
	ch := make(chan dialReply, 1)
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil, protocol.Fail("unreachable", "Connection closed")
	}
	t.pending[req.ID] = ch
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		delete(t.pending, req.ID)
		t.mu.Unlock()
	}()
	raw, err := json.Marshal(frame)
	if err != nil {
		return nil, err
	}
	if err = t.sendText(raw); err != nil {
		return nil, err
	}
	select {
	case rep := <-ch:
		if rep.err != nil {
			return nil, rep.err
		}
		var resp protocol.Response
		if err := protocol.Decode(rep.data, &resp); err != nil {
			return nil, protocol.Fail("internal", "Invalid tool response JSON")
		}
		if resp.Protocol != protocol.RtcToolProtocol || resp.ID != req.ID {
			return nil, protocol.Fail("internal", "Tool response identity mismatch")
		}
		return &resp, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.ctx.Done():
		return nil, protocol.Fail("unreachable", "Connection closed before response")
	}
}

func (t *ToolConn) deliver(id string, rep dialReply) {
	t.mu.Lock()
	ch := t.pending[id]
	t.mu.Unlock()
	if ch != nil {
		select {
		case ch <- rep:
		default:
		}
	}
}

func (t *ToolConn) onMessage(msg webrtc.DataChannelMessage) {
	if msg.IsString {
		t.handlePayload(msg.Data)
		return
	}
	data := msg.Data
	if t.recvBuf == nil {
		if len(data) < 4 {
			t.close(true)
			return
		}
		size := int(binary.BigEndian.Uint32(data[:4]))
		if size == 0 || size > protocol.RtcToolResponseLimit {
			t.close(true)
			return
		}
		t.recvBuf = make([]byte, size)
		t.recvLen = 0
		data = data[4:]
	}
	if len(data) > len(t.recvBuf)-t.recvLen {
		t.close(true)
		return
	}
	t.recvLen += copy(t.recvBuf[t.recvLen:], data)
	if t.recvLen == len(t.recvBuf) {
		raw := append([]byte(nil), t.recvBuf...)
		t.recvBuf = nil
		t.recvLen = 0
		t.handlePayload(raw)
	}
}

func (t *ToolConn) handlePayload(raw []byte) {
	// 先看是否有 protocol 字段（protocol.Response），否则按 RtcAuthResult（auth 回执）路由。
	var head struct {
		Protocol  string `json:"protocol"`
		RequestID string `json:"request_id"`
		ID        string `json:"id"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return
	}
	if head.Protocol != "" {
		t.deliver(head.RequestID, dialReply{data: raw})
		return
	}
	if head.ID == "" {
		return
	}
	var ack struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Fault `json:"error"`
	}
	if err := json.Unmarshal(raw, &ack); err != nil {
		return
	}
	if ack.Error != nil {
		t.deliver(head.ID, dialReply{err: ack.Error})
		return
	}
	t.deliver(head.ID, dialReply{data: ack.Result})
}

func (t *ToolConn) renewLoop() {
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(t.ctx, 15*time.Second)
			_ = t.Renew(ctx)
			cancel()
		}
	}
}

// OpenStream 在已认证的外呼连接上按标签（<command>:<name>）打开一条字节流通道。
// 从 input 读取的每条原始字节（1..64KiB）作为一条 DataChannel 消息写入；
// 对端回推的 [4B 大端长度][payload] 分片重组后，逐条完整消息调用 send(payload)。
// 阻塞至流结束（ctx 取消、input 关闭或对端断开时返回），帧格式与 peer.streamChannel 严格对称。
func (t *ToolConn) OpenStream(ctx context.Context, label string, input <-chan []byte, send func([]byte) error) error {
	if label == "" || len(label) > 128 {
		return protocol.Fail("invalid_argument", "Invalid stream label")
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return protocol.Fail("unreachable", "Connection closed")
	}
	ordered := true
	dc, err := t.pc.CreateDataChannel(label, &webrtc.DataChannelInit{Ordered: &ordered})
	t.mu.Unlock()
	if err != nil {
		return protocol.Fail("unreachable", err.Error())
	}
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		_ = dc.Close()
	}()

	var errMu sync.Mutex
	var firstErr error
	fail := func(err error) {
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
		cancel()
	}
	errResult := func() error {
		errMu.Lock()
		defer errMu.Unlock()
		if firstErr != nil {
			return firstErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return nil
	}

	opened := make(chan struct{})
	var openOnce sync.Once
	markOpen := func() { openOnce.Do(func() { close(opened) }) }
	dc.OnOpen(markOpen)
	if dc.ReadyState() == webrtc.DataChannelStateOpen {
		markOpen()
	}
	dc.OnClose(func() { fail(protocol.Fail("unreachable", "Stream channel closed")) })

	incoming := make(chan []byte, 256)
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		if len(msg.Data) == 0 || len(msg.Data) > protocol.RtcStreamMessageLimit*2 {
			fail(protocol.Fail("overloaded", "Stream frame too large"))
			return
		}
		cp := append([]byte(nil), msg.Data...)
		select {
		case incoming <- cp:
		case <-ctx.Done():
		}
	})

	openCtx, openCancel := context.WithTimeout(ctx, 15*time.Second)
	defer openCancel()
	select {
	case <-opened:
	case <-openCtx.Done():
		if err := errResult(); err != nil && ctx.Err() == nil {
			return err
		}
		return protocol.Fail("deadline_exceeded", "Stream channel open timed out")
	}

	// 上行写循环：input 关闭表示本地写入端结束，按半关闭语义关闭整条流。
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case raw, ok := <-input:
				if !ok {
					cancel()
					return
				}
				if len(raw) == 0 {
					continue
				}
				if len(raw) > 65536 {
					fail(protocol.Fail("invalid_argument", "Stream input message too large"))
					return
				}
				for dc.BufferedAmount() > 2<<20 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(5 * time.Millisecond):
					}
				}
				if err := dc.Send(raw); err != nil {
					fail(protocol.Fail("unreachable", err.Error()))
					return
				}
			}
		}
	}()

	// 下行重组循环：[uint32 大端长度][payload] 记录切分，逐条完整消息交 send。
	var pending []byte
	for {
		select {
		case <-ctx.Done():
			if err := errResult(); err != nil {
				return err
			}
			return nil
		case chunk, ok := <-incoming:
			if !ok {
				return errResult()
			}
			pending = append(pending, chunk...)
			for len(pending) >= 4 {
				size := int(binary.BigEndian.Uint32(pending[:4]))
				if size == 0 || size > protocol.RtcStreamMessageLimit {
					return protocol.Fail("invalid_response", "Invalid stream record size")
				}
				if len(pending) < 4+size {
					break
				}
				record := append([]byte(nil), pending[4:4+size]...)
				pending = pending[4+size:]
				if err := send(record); err != nil {
					return err
				}
			}
		}
	}
}

// Renew 立即向平台拉取续租票据并续租当前连接租约。
func (t *ToolConn) Renew(ctx context.Context) error {
	t.mu.Lock()
	connID, fp, getTicket := t.connID, t.fp, t.get
	t.mu.Unlock()
	if connID == "" || getTicket == nil {
		return protocol.Fail("unauthorized", "Connection not authenticated")
	}
	ticket, err := getTicket(ctx, t.id, fp, connID)
	if err != nil {
		return err
	}
	id := protocol.NewID("renew_")
	var out map[string]bool
	if err := t.authCall(ctx, id, protocol.RtcRequest{ID: id, Auth: "renew", Ticket: ticket}, &out); err != nil {
		return fmt.Errorf("renew failed: %w", err)
	}
	return nil
}
