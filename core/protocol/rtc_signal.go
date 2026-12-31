package protocol

// WebRTC 信令（对称 host ↔ host）：所有 peer 都在自己的 rtc.in 主题
// （u.{uid}.hdn.{host_id}.rtc.in）接收信令，并向对端的 rtc.in 发布信令。
// 数据面为 DataChannel（label = RtcChannel = "aic_rtc/1"，DTLS 强制加密，UDP host candidate
// LAN 直连，无 STUN/TURN/CA 证书依赖——身份锚点 = 经票据绑定验证的 DTLS 指纹）。

// RTC 信令种类（RtcSignal.Kind）。
const (
	RtcOffer     = "offer"     // 对端发起：SDP offer
	RtcAnswer    = "answer"    // 对端应答：SDP answer
	RtcCandidate = "candidate" // 双向：trickle ICE candidate
	RtcBye       = "bye"       // 双向：主动关闭连接
)

// RtcSignal 是 rtc.in 上的对称信令信封。
type RtcSignal struct {
	From string `json:"from"`         // 发送方 host_id（接收方据此向对端 rtc.in 回包并核对来源）
	To   string `json:"to,omitempty"` // 目标 host_id（发送方据此投递到 u.{uid}.hdn.{To}.rtc.in）
	PC   string `json:"pc"`           // 连接 id（关联 offer/answer/trickle 全流程）
	Kind string `json:"kind"`         // RtcOffer / RtcAnswer / RtcCandidate / RtcBye
	SDP  string `json:"sdp,omitempty"`
	// Candidate 是 trickle ICE 候选的 JSON 字符串（浏览器 RTCIceCandidate.toJSON()
	// 与 pion ICECandidate.ToJSON() 同为 ICECandidateInit 形状，直接对传）。
	Candidate string `json:"candidate,omitempty"`
}
