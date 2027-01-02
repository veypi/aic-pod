package gui

import (
	"errors"

	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/exec/host"
)

// 桌面 WebView 的 host 通知桥：host 在自己唯一的 NATS 连接上订阅与发布信令，
// 网页通过 $client（window.aicHost）调 host_sub / host_unsub / host_pub / host_status，
// 并收 MyGo 事件 host.notify（bridge.js 转发为 window.aicHost 的 host.notify 事件）。
// 网页自身没有任何 NATS 连接，桥也不提供 request-reply。

var hostBridgeNotifyEvent = mygo.NewEvent[host.BridgeEvent]("host.notify")

func init() {
	host.SetBridgeEventSink(func(ev host.BridgeEvent) {
		_ = hostBridgeNotifyEvent.Broadcast(ev)
	})
}

func hostBridgeCall(method string, params []byte) (any, error) {
	ok := map[string]any{"ok": true}
	switch method {
	case "host_status":
		if c := host.CurrentClient(); c != nil {
			return c.BridgeStatus(), nil
		}
		return map[string]any{"connected": false, "host_id": ""}, nil
	case "host_sub":
		var p struct {
			SubID  string `json:"sub_id"`
			Suffix string `json:"suffix"`
			Owner  string `json:"owner"`
		}
		if err := decode(params, &p); err != nil {
			return nil, err
		}
		c := host.CurrentClient()
		if c == nil {
			return nil, errors.New("host is not running")
		}
		if err := c.BridgeSub(p.SubID, p.Suffix, p.Owner); err != nil {
			return nil, err
		}
		return ok, nil
	case "host_unsub":
		var p struct {
			SubID string `json:"sub_id"`
			Owner string `json:"owner"`
		}
		if err := decode(params, &p); err != nil {
			return nil, err
		}
		if c := host.CurrentClient(); c != nil {
			c.BridgeUnsub(p.SubID, p.Owner)
		}
		return ok, nil
	case "host_pub":
		var p struct {
			Suffix string `json:"suffix"`
			Data   string `json:"data"`
		}
		if err := decode(params, &p); err != nil {
			return nil, err
		}
		c := host.CurrentClient()
		if c == nil {
			return nil, errors.New("host is not running")
		}
		if err := c.BridgePub(p.Suffix, []byte(p.Data)); err != nil {
			return nil, err
		}
		return ok, nil
	}
	return nil, errors.New("unsupported host bridge method: " + method)
}
