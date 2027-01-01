package host

import (
	"context"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
	"github.com/veypi/aic-pod/exec/execution"
)

// OpenHostStream 是本机 aicHost 的统一命令流入口（供原生桥/本机界面调用，不经云端中转）：
//   - targetHostID 为空或等于本机 host_id：本地直接解析 <command>:<name> 流绑定，直连本机 loopback TCP；
//   - targetHostID 为远端 host：由本机 Go Client 发起 WebRTC aic_rtc/1，在对端打开同名流通道。
//
// 阻塞至流结束；关闭 ctx 或关闭 input 即终止流。input 每条元素为一段原始字节，send 每收到一条上游完整消息调用一次。
func (c *Client) OpenHostStream(ctx context.Context, targetHostID, command, name string, input <-chan []byte, send func([]byte) error) error {
	if !protocol.ValidName(command) || !ValidStreamPart(name) {
		return protocol.Fail("invalid_argument", "Invalid stream command or name")
	}
	label := command + ":" + name
	if targetHostID == "" || targetHostID == c.hostID {
		if c.cmds == nil {
			return protocol.Fail("unavailable", "Command hub is not initialized")
		}
		relay, ok := c.cmds.streamResolver(label)
		if !ok {
			return protocol.Fail("not_found", "Stream is not available: "+label)
		}
		sid := execution.SessionFromContext(ctx)
		if sid == "" {
			sid = "local-ui"
		}
		caller := protocol.Caller{
			Direct: true, Scope: "", Subject: c.uid, ConnectionID: "local-ui", Origin: sid,
			Expiry: func() time.Time { return time.Now().Add(time.Minute) },
		}
		return relay(ctx, caller, input, send)
	}
	conn, err := c.getOrOpenRemoteConn(ctx, targetHostID)
	if err != nil {
		return err
	}
	return conn.OpenStream(ctx, label, input, send)
}

// ValidStreamPart 校验流命令别名/流名的基本形态（与命令注册标签命名空间一致）。
func ValidStreamPart(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' {
			continue
		}
		if i > 0 && (r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}
