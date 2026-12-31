// 已认证 host ↔ host 数据通道（WebRTC `aic_rtc/1`）信封。云端 ↔ host NATS 使用 ToolProtocol（"aic/1"）。
package protocol

const (
	// RtcToolProtocol 是 WebRTC 工具帧内层 Request/Response.protocol 值（host ↔ host）。
	RtcToolProtocol = "aic_rtc/1"
	// RtcChannel 是 WebRTC 工具 DataChannel 标签。
	RtcChannel = "aic_rtc/1"
)

// RtcBrowserChannel 是前端宿主 Browser UI 的默认流标签（历史内置 browser
// 清单的清单值）。生产侧已无登记方：技能包的流通道由 command hub 以
// `<alias>:<stream>` 承载，浏览器画面入口是技能自带 UI。常量保留给前端
// 默认值，确认前端下线后可删。
const RtcBrowserChannel = "aic-browser"

// RtcStreamMessageLimit 是流转发通道的单消息上限（通用，非 browser 专属）。
const RtcStreamMessageLimit = 16 << 20

// Tool responses larger than one chunk use binary frames: uint32 BE payload
// length, then ordered chunks of the original JSON. Requests remain JSON text.
const RtcToolResponseLimit = 16 << 20
const RtcToolResponseChunkSize = 16 << 10

// Exactly one authentication or platform request per frame.
type RtcRequest struct {
	Tool          *Request `json:"tool,omitempty"`
	ID            string   `json:"id,omitempty"`
	Auth          string   `json:"auth,omitempty"`
	Ticket        string   `json:"ticket,omitempty"`
	GrantApproved bool     `json:"grant_approved,omitempty"`
}
type RtcAuthResult struct {
	ID     string `json:"id"`
	Result any    `json:"result,omitempty"`
	Error  *Fault `json:"error,omitempty"`
}

func (r RtcRequest) Validate() error {
	if r.GrantApproved && (r.Tool == nil || r.Tool.Action != ActionExec) {
		return Fail("invalid_argument", "Approval belongs to an exec request")
	}
	count := 0
	if r.Auth != "" {
		count++
		if !ValidID(r.ID) || r.Ticket == "" || r.GrantApproved {
			return Fail("invalid_argument", "Invalid authentication frame")
		}
	}
	if r.Tool != nil {
		count++
		if r.Tool.Protocol != RtcToolProtocol {
			return Fail("unsupported", "Invalid RTC protocol")
		}
		if err := r.Tool.Validate(); err != nil {
			return err
		}
	}
	if count != 1 || r.Auth == "" && (r.ID != "" || r.Ticket != "") {
		return Fail("invalid_argument", "Expected exactly one frame payload")
	}
	return nil
}
