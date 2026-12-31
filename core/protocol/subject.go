package protocol

import (
	"fmt"
	"strings"
)

// 执行目标：_host 的合法取值中无需解析为物理 host 的保留字。
const HostCloud = "cloud"

// NATS 主题按方向与角色正交划分，统一使用裸 host_id（不带 credVer、不加前缀）：
//   - hdn（host downlink）：发往 host 的请求与信令（tools.req / rtc.in）。
//   - hup（host uplink）：host 发出的生命周期声明（caps / presence）。
// 权限边界由 JWT Pub/Sub 白名单保证：tools.req 只有平台能发布，hup 各 host 只能发自己的。

// validSeg 校验 subject 段：非空且不含 . * > 与空白。
func validSeg(s string) bool {
	return s != "" && !strings.ContainsAny(s, ".*> \t\r\n")
}

func validSubjectParts(uid, hostID string) error {
	if !validSeg(uid) || !validSeg(hostID) {
		return fmt.Errorf("proto: invalid uid/hostID segment")
	}
	return nil
}

// HostToolReqSubject 是发往某 Host 的工具请求主题：u.{uid}.hdn.{host_id}.tools.req
// （云端 → host，exec/fs/cancel 共用；session_id 在信封 origin 字段）。
func HostToolReqSubject(uid, hostID string) (string, error) {
	if err := validSubjectParts(uid, hostID); err != nil {
		return "", err
	}
	return fmt.Sprintf("u.%s.hdn.%s.tools.req", uid, hostID), nil
}

// HostRTCInSubject 是某 Host 接收 WebRTC 信令的主题：u.{uid}.hdn.{host_id}.rtc.in。
// 双向信令（offer/answer/candidate/bye）统一发往对端这一条主题，RtcSignal.From 标识发送方。
func HostRTCInSubject(uid, hostID string) (string, error) {
	if err := validSubjectParts(uid, hostID); err != nil {
		return "", err
	}
	return fmt.Sprintf("u.%s.hdn.%s.rtc.in", uid, hostID), nil
}

// CapsSubject 能力声明：u.{uid}.hup.{host_id}.caps
func CapsSubject(uid, hostID string) (string, error) {
	if err := validSubjectParts(uid, hostID); err != nil {
		return "", err
	}
	return fmt.Sprintf("u.%s.hup.%s.caps", uid, hostID), nil
}

// PresenceSubject 心跳：u.{uid}.hup.{host_id}.presence
func PresenceSubject(uid, hostID string) (string, error) {
	if err := validSubjectParts(uid, hostID); err != nil {
		return "", err
	}
	return fmt.Sprintf("u.%s.hup.%s.presence", uid, hostID), nil
}
