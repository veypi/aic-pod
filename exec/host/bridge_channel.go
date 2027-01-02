package host

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

// 原生 host 通知/信令桥：网页经原生桥（$client / window.aicHost）请求订阅或发布信令，
// host 在自己持有的同一条 NATS 连接（与 tools.req / rtc.in 共用）上执行订阅，
// 收到的消息通过 BridgeEventSink 推回原生壳再广播给 WebView。
// 网页自身不建立任何 NATS 连接、不直接订阅 NATS subject。
//
// 安全边界：subject 由 host 强制拼 u.{host.uid}. 前缀，桥后缀白名单与 host JWT
// Sub.Allow / Pub.Allow 精确对齐（sub 限 s./aigc. 与自身精确 rtc.in，pub 限 hdn.{id}.rtc.in），
// 拒绝 tools.req / hup 等 host 控制主题与越界通配符。桥不提供 request-reply：
// JWT Pub.Allow 内没有任何 request 应答主题，桥层不再暴露必然失败的 host_request。

const (
	BridgeEventMsg   = "msg"
	BridgeEventState = "state"
)

var bridgeFlushTimeout = 2 * time.Second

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
	token  *int // 物理订阅句柄代次标识，迟到旧句柄回调凭 token 比对丢弃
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

func validBridgeTokens(s string, allowWildcards bool) bool {
	if s == "" || s != strings.TrimSpace(s) || len(s) > 512 || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") || strings.Contains(s, "..") {
		return false
	}
	parts := strings.Split(s, ".")
	for _, part := range parts {
		if part == "" {
			return false
		}
		if part == "*" {
			if !allowWildcards {
				return false
			}
			continue
		}
		for _, r := range part {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
				continue
			default:
				return false
			}
		}
	}
	return true
}

func hasUnsafeBridgeSubject(s string) bool {
	return strings.Contains(s, "tools.req") || s == "hup" || strings.HasPrefix(s, "hup.") || strings.Contains(s, ".hup.")
}

// validBridgeSubSuffix 只放行桥实际使用且 JWT Sub.Allow 覆盖的主题：
// s.* / s.{sid} / s.*.stream / aigc.* 通知流，以及自身精确 hdn.{selfHostID}.rtc.in 信令。
func validBridgeSubSuffix(suffix, selfHostID string) bool {
	if !validBridgeTokens(suffix, true) || hasUnsafeBridgeSubject(suffix) {
		return false
	}
	if strings.HasPrefix(suffix, "s.") || strings.HasPrefix(suffix, "aigc.") {
		return true
	}
	return selfHostID != "" && suffix == "hdn."+selfHostID+".rtc.in"
}

// validBridgePubSuffix 只放行 hdn.{targetHostID}.rtc.in 信令发布（对齐 JWT Pub.Allow 的 u.{uid}.hdn.*.rtc.in）。
func validBridgePubSuffix(suffix string) bool {
	if !validBridgeTokens(suffix, false) || hasUnsafeBridgeSubject(suffix) {
		return false
	}
	parts := strings.Split(suffix, ".")
	return len(parts) == 4 && parts[0] == "hdn" && parts[1] != "" && parts[2] == "rtc" && parts[3] == "in"
}

func validBridgeSubID(id string) bool {
	return id != "" && len(id) <= 128 && strings.TrimSpace(id) == id
}

func validBridgeOwner(owner string) bool {
	return owner != "" && len(owner) <= 128 && strings.TrimSpace(owner) == owner
}

func (c *Client) bridgeSubscribeOn(nc *nats.Conn, subID, suffix string, token *int) (*nats.Subscription, error) {
	full := "u." + c.uid + "." + suffix
	return nc.Subscribe(full, func(m *nats.Msg) {
		c.bridgeMu.Lock()
		entry, stillActive := c.bridgeSubs[subID]
		active := stillActive && entry.token == token && entry.suffix == suffix
		c.bridgeMu.Unlock()
		if !active {
			return
		}
		emitBridgeEvent(BridgeEvent{Type: BridgeEventMsg, SubID: subID, Subject: m.Subject, Data: string(m.Data)})
	})
}

// BridgeSub 让 host 在自己的 NATS 连接上订阅 u.{uid}.{suffix}，消息推给宿主桥事件出口。
// owner 标识工作区页面代次：新代次首次订阅时原子接管并退订上一代全部残留桥订阅。
func (c *Client) BridgeSub(subID, suffix, owner string) error {
	if !validBridgeSubID(subID) || !validBridgeSubSuffix(suffix, c.hostID) || !validBridgeOwner(owner) {
		return errors.New("invalid host bridge subscription id, suffix or owner")
	}
	nc := c.connection()
	if nc == nil || !nc.IsConnected() {
		return errors.New("host NATS is not connected")
	}
	c.bridgeMu.Lock()
	if c.bridgeSubs == nil {
		c.bridgeSubs = make(map[string]bridgeSubEntry)
	}
	if c.bridgeOwner != owner {
		for id, entry := range c.bridgeSubs {
			if entry.sub != nil {
				_ = entry.sub.Unsubscribe()
			}
			delete(c.bridgeSubs, id)
		}
		c.bridgeOwner = owner
	}
	if prev, ok := c.bridgeSubs[subID]; ok && prev.sub != nil {
		_ = prev.sub.Unsubscribe()
	}
	token := new(int)
	sub, err := c.bridgeSubscribeOn(nc, subID, suffix, token)
	if err != nil {
		delete(c.bridgeSubs, subID)
		c.bridgeMu.Unlock()
		return err
	}
	c.bridgeSubs[subID] = bridgeSubEntry{suffix: suffix, sub: sub, token: token}
	c.bridgeMu.Unlock()

	if err := nc.FlushTimeout(bridgeFlushTimeout); err != nil {
		// SUB 是否已到达服务端不可知：按 token 摘除 map 项并退订本地物理句柄，
		// 防止页面认为订阅失败而后续仍收到该 subID 推送。owner 代次接管已生效，
		// 保留新 owner 不复活上一代订阅。
		_ = sub.Unsubscribe()
		c.bridgeMu.Lock()
		if entry, ok := c.bridgeSubs[subID]; ok && entry.token == token {
			delete(c.bridgeSubs, subID)
		}
		c.bridgeMu.Unlock()
		return err
	}
	return nil
}

// BridgeUnsub 取消指定桥订阅（幂等）。owner 与当前桥代次不符时视为上一代页面迟到的退订，直接忽略。
func (c *Client) BridgeUnsub(subID, owner string) {
	c.bridgeMu.Lock()
	defer c.bridgeMu.Unlock()
	if c.bridgeOwner != owner {
		return
	}
	if entry, ok := c.bridgeSubs[subID]; ok {
		if entry.sub != nil {
			_ = entry.sub.Unsubscribe()
		}
		delete(c.bridgeSubs, subID)
	}
}

// BridgePub 经 host 的 NATS 连接发布到 u.{uid}.hdn.{target}.rtc.in（RTC 信令）。
func (c *Client) BridgePub(suffix string, data []byte) error {
	if !validBridgePubSuffix(suffix) {
		return errors.New("invalid host bridge publish suffix")
	}
	nc := c.connection()
	if nc == nil || !nc.IsConnected() {
		return errors.New("host NATS is not connected")
	}
	return nc.Publish("u."+c.uid+"."+suffix, data)
}

// resubscribeBridgeSubs 在替换后的底层 NATS 连接上重挂全部期望的桥订阅，并发出 connected 状态。
func (c *Client) resubscribeBridgeSubs(nc *nats.Conn) {
	c.bridgeMu.Lock()
	for id, entry := range c.bridgeSubs {
		if entry.sub != nil {
			_ = entry.sub.Unsubscribe()
		}
		token := new(int)
		sub, err := c.bridgeSubscribeOn(nc, id, entry.suffix, token)
		if err != nil {
			sub = nil
		}
		c.bridgeSubs[id] = bridgeSubEntry{suffix: entry.suffix, sub: sub, token: token}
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
