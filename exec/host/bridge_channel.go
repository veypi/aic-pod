package host

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

// 原生 host 通知/信令桥：网页经原生桥（$client / window.aicHost）请求订阅，
// host 在自己持有的同一条 NATS 连接（与 tools.req / rtc.in 共用）上执行订阅，
// 收到的消息通过 BridgeEventSink 推回原生壳再广播给 WebView。
// 网页自身不建立任何 NATS 连接、不直接订阅 NATS subject。
//
// 安全边界：subject 由 host 强制拼 u.{host.uid}. 前缀，host JWT 的 Sub.Allow/Pub.Allow
// 由平台 Auth Callout 限定；桥额外拒绝 tools.req / hup 等 host 控制主题，防止网页截走工具请求。

const (
	BridgeEventMsg   = "msg"
	BridgeEventState = "state"
)

type BridgeEvent struct {
	Type    string `json:"type"` // "msg" | "state"
	SubID   string `json:"sub_id,omitempty"`
	Subject string `json:"subject,omitempty"`
	Data    string `json:"data,omitempty"`
	State   string `json:"state,omitempty"` // "connected" | "disconnected"
}

type bridgeSubEntry struct {
	suffix string
	sub    *nats.Subscription
}

var bridgeEventBus struct {
	sync.RWMutex
	sink func(BridgeEvent)
}

// SetBridgeEventSink 注册宿主桥事件出口（原生壳 GUI 初始化时注册一次）。
func SetBridgeEventSink(fn func(BridgeEvent)) {
	bridgeEventBus.Lock()
	bridgeEventBus.sink = fn
	bridgeEventBus.Unlock()
}

func emitBridgeEvent(ev BridgeEvent) {
	bridgeEventBus.RLock()
	fn := bridgeEventBus.sink
	bridgeEventBus.RUnlock()
	if fn != nil {
		fn(ev)
	}
}

// BridgeStatus 返回宿主当前 host_id 与 NATS 连接状态（供页面桥判断 host 是否可订阅）。
func (c *Client) BridgeStatus() map[string]any {
	nc := c.connection()
	return map[string]any{"connected": nc != nil && nc.IsConnected(), "host_id": c.hostID}
}

func validBridgeSuffix(suffix string, allowWildcards bool) bool {
	s := strings.TrimSpace(suffix)
	if s == "" || s != suffix || len(s) > 512 || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") || strings.Contains(s, "..") {
		return false
	}
	if strings.Contains(s, "tools.req") || strings.HasPrefix(s, "hup.") || strings.Contains(s, ".hup.") {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			continue
		case allowWildcards && (r == '*' || r == '>'):
			continue
		default:
			return false
		}
	}
	return true
}

func validBridgeSubID(id string) bool {
	return id != "" && len(id) <= 128 && strings.TrimSpace(id) == id
}

func (c *Client) bridgeSubscribeOn(nc *nats.Conn, subID, suffix string) (*nats.Subscription, error) {
	full := "u." + c.uid + "." + suffix
	return nc.Subscribe(full, func(m *nats.Msg) {
		c.bridgeMu.Lock()
		_, stillActive := c.bridgeSubs[subID]
		c.bridgeMu.Unlock()
		if !stillActive {
			return
		}
		emitBridgeEvent(BridgeEvent{Type: BridgeEventMsg, SubID: subID, Subject: m.Subject, Data: string(m.Data)})
	})
}

// BridgeSub 让 host 在自己的 NATS 连接上订阅 u.{uid}.{suffix}，消息推给宿主桥事件出口。
func (c *Client) BridgeSub(subID, suffix string) error {
	if !validBridgeSubID(subID) || !validBridgeSuffix(suffix, true) {
		return errors.New("invalid host bridge subscription id or suffix")
	}
	nc := c.connection()
	if nc == nil || !nc.IsConnected() {
		return errors.New("host NATS is not connected")
	}
	c.bridgeMu.Lock()
	defer c.bridgeMu.Unlock()
	if c.bridgeSubs == nil {
		c.bridgeSubs = make(map[string]bridgeSubEntry)
	}
	if prev, ok := c.bridgeSubs[subID]; ok && prev.sub != nil {
		_ = prev.sub.Unsubscribe()
	}
	sub, err := c.bridgeSubscribeOn(nc, subID, suffix)
	if err != nil {
		delete(c.bridgeSubs, subID)
		return err
	}
	c.bridgeSubs[subID] = bridgeSubEntry{suffix: suffix, sub: sub}
	return nil
}

// BridgeUnsub 取消指定桥订阅（幂等）。
func (c *Client) BridgeUnsub(subID string) {
	c.bridgeMu.Lock()
	defer c.bridgeMu.Unlock()
	if entry, ok := c.bridgeSubs[subID]; ok {
		if entry.sub != nil {
			_ = entry.sub.Unsubscribe()
		}
		delete(c.bridgeSubs, subID)
	}
}

// BridgePub 经 host 的 NATS 连接发布到 u.{uid}.{suffix}（如 rtc.in 信令）。
func (c *Client) BridgePub(suffix string, data []byte) error {
	if !validBridgeSuffix(suffix, false) {
		return errors.New("invalid host bridge publish suffix")
	}
	nc := c.connection()
	if nc == nil || !nc.IsConnected() {
		return errors.New("host NATS is not connected")
	}
	return nc.Publish("u."+c.uid+"."+suffix, data)
}

// BridgeRequest 经 host 的 NATS 连接发起 request-reply，返回响应文本。
func (c *Client) BridgeRequest(ctx context.Context, suffix string, data []byte, timeout time.Duration) (string, error) {
	if !validBridgeSuffix(suffix, false) {
		return "", errors.New("invalid host bridge request suffix")
	}
	if timeout < time.Second {
		timeout = 30 * time.Second
	}
	if timeout > 180*time.Second {
		timeout = 180 * time.Second
	}
	nc := c.connection()
	if nc == nil || !nc.IsConnected() {
		return "", errors.New("host NATS is not connected")
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := nc.RequestWithContext(rctx, "u."+c.uid+"."+suffix, data)
	if err != nil {
		return "", err
	}
	return string(resp.Data), nil
}

// resubscribeBridgeSubs 在新的底层 NATS 连接上重挂全部期望的桥订阅，并发出 connected 状态。
func (c *Client) resubscribeBridgeSubs(nc *nats.Conn) {
	c.bridgeMu.Lock()
	for id, entry := range c.bridgeSubs {
		if entry.sub != nil {
			_ = entry.sub.Unsubscribe()
			entry.sub = nil
		}
		sub, err := c.bridgeSubscribeOn(nc, id, entry.suffix)
		if err == nil {
			entry.sub = sub
		}
		c.bridgeSubs[id] = entry
	}
	c.bridgeMu.Unlock()
	emitBridgeEvent(BridgeEvent{Type: BridgeEventState, State: "connected"})
}

// detachBridgeSubHandles 底层连接替换/关闭前释放旧句柄但保留期望配置，便于新连接恢复。
func (c *Client) detachBridgeSubHandles() {
	c.bridgeMu.Lock()
	defer c.bridgeMu.Unlock()
	for id, entry := range c.bridgeSubs {
		if entry.sub != nil {
			_ = entry.sub.Unsubscribe()
			entry.sub = nil
			c.bridgeSubs[id] = entry
		}
	}
}
