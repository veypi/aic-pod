// Package rtc transports AIC tool envelopes over authenticated, reliable WebRTC channels.
// It has no filesystem or UI command dispatch: all business calls enter Dispatch.
package rtc

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"github.com/veypi/aic-pod/core/protocol"
	"net"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

const maxPeerConnections = 16

type Config struct {
	HostID string
	// TicketPublicKey 是平台 Ed25519 公钥（验 RtcTicket 用，不依赖设备 client_secret）。
	UserID          string
	TicketPublicKey ed25519.PublicKey
	Now             func() time.Time // 可选时钟（测试注入）
	Send            func(*protocol.RtcSignal)
	// Dispatch/Disconnect 直接接业务分发与断连清理的方法值。
	Dispatch   func(context.Context, protocol.Caller, protocol.Request) protocol.Response
	Disconnect func(protocol.Caller)
	// Streams 按 DataChannel 标签解析流转发执行体（通道开启时现查注册表，
	// 运行期新增的流式服务无需重启 RTC）；未命中 = 关闭该通道。
	Streams func(label string) (StreamRelay, bool)
	Logf    func(string, ...any)
}
type Service struct {
	cfg      Config
	api      *webrtc.API
	conn     *net.UDPConn
	mu       sync.Mutex
	pcs      map[string]*peer
	out      map[string]*ToolConn // 本端主动外呼的 peer（pc id 索引）
	consumed map[string]time.Time // 一次性 ticket 消费缓存（ticket ID → 准入过期）
	closed   bool
	done     chan struct{}
	logf     func(string, ...any)
}

func New(cfg Config) (*Service, error) {
	if !protocol.ValidID(cfg.HostID) || !protocol.ValidID(cfg.UserID) || len(cfg.TicketPublicKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("rtc: HostID, UserID and a valid Ed25519 TicketPublicKey are required")
	}
	if cfg.Dispatch == nil || cfg.Disconnect == nil || cfg.Send == nil {
		return nil, fmt.Errorf("rtc: Dispatch, Disconnect and Send are required")
	}
	cfg.TicketPublicKey = append(ed25519.PublicKey(nil), cfg.TicketPublicKey...)
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 0})
	if err != nil {
		return nil, fmt.Errorf("rtc: udp listen: %w", err)
	}
	se := webrtc.SettingEngine{}
	se.SetICEUDPMux(ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: conn}))
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeQueryOnly)
	se.SetSCTPMaxMessageSize(1 << 20)
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	s := &Service{cfg: cfg, api: webrtc.NewAPI(webrtc.WithSettingEngine(se)), conn: conn, pcs: map[string]*peer{}, out: map[string]*ToolConn{}, consumed: map[string]time.Time{}, done: make(chan struct{}), logf: cfg.Logf}
	go s.maintain()
	return s, nil
}
func (s *Service) maintain() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			now := s.now()
			s.mu.Lock()
			for id, until := range s.consumed {
				if !until.After(now) {
					delete(s.consumed, id)
				}
			}
			peers := make([]*peer, 0, len(s.pcs))
			for _, p := range s.pcs {
				peers = append(peers, p)
			}
			s.mu.Unlock()
			for _, p := range peers {
				p.expire(now)
			}
		}
	}
}
func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.done)
	peers := s.pcs
	s.pcs = map[string]*peer{}
	outs := s.out
	s.out = map[string]*ToolConn{}
	s.mu.Unlock()
	for _, p := range peers {
		p.close()
	}
	for _, t := range outs {
		t.close(false)
	}
	_ = s.conn.Close()
}
func (s *Service) drop(p *peer) {
	s.mu.Lock()
	if s.pcs[p.id] == p {
		delete(s.pcs, p.id)
	}
	s.mu.Unlock()
	p.close()
}

// sendSignal 补齐对称信令的 From/To 后发布（宿主将信令投递到 To 的 rtc.in 主题）。
func (s *Service) sendSignal(to string, sig *protocol.RtcSignal) {
	sig.From = s.cfg.HostID
	sig.To = to
	s.cfg.Send(sig)
}

func (s *Service) HandleSignal(sig *protocol.RtcSignal) {
	if sig == nil || !protocol.ValidID(sig.PC) || sig.From == "" || (sig.To != "" && sig.To != s.cfg.HostID) {
		return
	}
	switch sig.Kind {
	case protocol.RtcOffer:
		s.offer(sig)
		return
	case protocol.RtcBye:
		s.mu.Lock()
		p := s.pcs[sig.PC]
		t := s.out[sig.PC]
		s.mu.Unlock()
		if p != nil {
			s.drop(p)
		}
		if t != nil {
			t.close(false)
		}
		return
	case protocol.RtcAnswer:
		s.mu.Lock()
		t := s.out[sig.PC]
		s.mu.Unlock()
		if t != nil {
			t.handleAnswer(sig)
		}
		return
	case protocol.RtcCandidate:
		if len(sig.Candidate) > 8192 {
			return
		}
		var c webrtc.ICECandidateInit
		if json.Unmarshal([]byte(sig.Candidate), &c) != nil {
			return
		}
		s.mu.Lock()
		p := s.pcs[sig.PC]
		t := s.out[sig.PC]
		s.mu.Unlock()
		if p != nil {
			_ = p.pc.AddICECandidate(c)
		} else if t != nil {
			_ = t.pc.AddICECandidate(c)
		}
	}
}

// newPeer 构造 peer。created 必须打 s.now()（host 装配平台校准时钟）。
func (s *Service) newPeer(id string, pc *webrtc.PeerConnection, ctx context.Context, cancel context.CancelFunc) *peer {
	return &peer{s: s, id: id, pc: pc, ctx: ctx, cancel: cancel, created: s.now(), requests: make(chan struct{}, 32), streams: map[string]*webrtc.DataChannel{}}
}

func (s *Service) offer(sig *protocol.RtcSignal) {
	if len(sig.SDP) == 0 || len(sig.SDP) > protocol.MaxMessageBytes {
		return
	}
	s.mu.Lock()
	// Duplicate offers cannot replace an authenticated peer with the same ID.
	if s.closed || s.pcs[sig.PC] != nil || len(s.pcs) >= maxPeerConnections {
		s.mu.Unlock()
		return
	}
	pc, err := s.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := s.newPeer(sig.PC, pc, ctx, cancel)
	p.callerHostID = sig.From
	s.pcs[sig.PC] = p
	s.mu.Unlock()
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c != nil {
			b, _ := json.Marshal(c.ToJSON())
			s.sendSignal(sig.From, &protocol.RtcSignal{PC: p.id, Kind: protocol.RtcCandidate, Candidate: string(b)})
		}
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		if st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateClosed || st == webrtc.PeerConnectionStateDisconnected {
			s.drop(p)
		}
	})
	pc.OnDataChannel(p.channel)
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sig.SDP}); err != nil {
		s.drop(p)
		return
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		s.drop(p)
		return
	}
	if err = pc.SetLocalDescription(answer); err != nil {
		s.drop(p)
		return
	}
	s.sendSignal(sig.From, &protocol.RtcSignal{PC: p.id, Kind: protocol.RtcAnswer, SDP: pc.LocalDescription().SDP})
}
