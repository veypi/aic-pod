package gui

import (
	"context"
	"errors"
	"time"

	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/exec/host"
)

// 桌面 WebView 的 host 通知桥：host 在自己唯一的 NATS 连接上订阅执行与通知，
// 网页通过 $client（window.aicHost）调 host_sub / host_unsub / host_pub / host_request，
// 并收 MyGo 事件 host.notify（bridge.js 转发为 window.aicHost 的 host.notify 事件）。
// 网页自身没有任何 NATS 连接。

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
		}
		if err := decode(params, &p); err != nil {
			return nil, err
		}
		c := host.CurrentClient()
		if c == nil {
			return nil, errors.New("host is not running")
		}
		if err := c.BridgeSub(p.SubID, p.Suffix); err != nil {
			return nil, err
		}
		return ok, nil
	case "host_unsub":
		var p struct {
			SubID string `json:"sub_id"`
		}
		if err := decode(params, &p); err != nil {
			return nil, err
		}
		if c := host.CurrentClient(); c != nil {
			c.BridgeUnsub(p.SubID)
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
	case "host_request":
		var p struct {
			Suffix    string `json:"suffix"`
			Data      string `json:"data"`
			TimeoutMS int    `json:"timeout_ms"`
		}
		if err := decode(params, &p); err != nil {
			return nil, err
		}
		c := host.CurrentClient()
		if c == nil {
			return nil, errors.New("host is not running")
		}
		timeout := time.Duration(p.TimeoutMS) * time.Millisecond
		ctx, cancel := context.WithTimeout(context.Background(), timeout+5*time.Second)
		defer cancel()
		data, err := c.BridgeRequest(ctx, p.Suffix, []byte(p.Data), timeout)
		if err != nil {
			return nil, err
		}
		return map[string]any{"data": data}, nil
	}
	return nil, errors.New("unsupported host bridge method: " + method)
}
