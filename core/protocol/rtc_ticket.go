package protocol

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const ticketDomain = "aic/host/direct-ticket/v2"
const RtcTicketAdmissionTTL = time.Minute
const RtcAuthorizationLease = 5 * time.Minute

// RtcTicket is authenticated as the exact encoded payload, not reserialized by a
// verifier. Admission expiry and connection authorization expiry are distinct.
// 由平台 Ed25519 私钥签名，目标 host 用平台公钥验签——不依赖 per-host client_secret。
type RtcTicket struct {
	Domain string `json:"domain"`
	// HostID 是被叫（执行目标）host_id。
	HostID string `json:"host_id"`
	// CallerHostID 是发起方 host_id（host ↔ host 互调时填写；可空表示管理页/无 host 上下文调用方）。
	CallerHostID string `json:"caller_host_id,omitempty"`
	UserID       string `json:"user_id"`
	PCID         string `json:"pc_id"`
	Fingerprint  string `json:"fingerprint"`
	ConnectionID string `json:"connection_id,omitempty"`
	// SessionID 绑定调用方会话 id（云端/上层归属事实，不能由脚本冒认）。
	SessionID string `json:"session_id,omitempty"`
	// AgentID 绑定调用方 Agent id（随租约进入被叫 caller.AgentID 与 AIC_AGENTID）。
	AgentID    string `json:"agent_id,omitempty"`
	ID         string `json:"jti"`
	IssuedAt   int64  `json:"issued_at"`
	ExpiresAt  int64  `json:"expires_at"`
	LeaseUntil int64  `json:"lease_until"`
}

func NormalizeFingerprint(s string) (string, error) {
	p := strings.Fields(s)
	if len(p) != 2 || strings.ToLower(p[0]) != "sha-256" {
		return "", Fail("invalid_argument", "Expected SHA-256 DTLS fingerprint")
	}
	raw := strings.ReplaceAll(p[1], ":", "")
	data, err := hex.DecodeString(raw)
	if err != nil || len(data) != 32 {
		return "", Fail("invalid_argument", "Invalid DTLS fingerprint")
	}
	groups := make([]string, len(data))
	for i, b := range data {
		groups[i] = fmt.Sprintf("%02X", b)
	}
	return "sha-256 " + strings.Join(groups, ":"), nil
}

// SignRtcTicket 用平台 Ed25519 私钥签发票据。
func SignRtcTicket(priv ed25519.PrivateKey, ticket RtcTicket, now time.Time) (string, error) {
	ticket.Domain = ticketDomain
	if ticket.ID == "" {
		id := NewID("t_")
		ticket.ID = id
	}
	ticket.IssuedAt = now.Unix()
	ticket.ExpiresAt = now.Add(RtcTicketAdmissionTTL).Unix()
	ticket.LeaseUntil = now.Add(RtcAuthorizationLease).Unix()
	fp, err := NormalizeFingerprint(ticket.Fingerprint)
	if err != nil {
		return "", err
	}
	ticket.Fingerprint = fp
	if err := ticket.validate(now); err != nil {
		return "", err
	}
	if len(priv) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("invalid Ed25519 private key")
	}
	payload, err := json.Marshal(ticket)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	sig := ed25519.Sign(priv, []byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// VerifyRtcTicket 用平台 Ed25519 公钥验签票据。
func VerifyRtcTicket(pub ed25519.PublicKey, raw string, now time.Time) (RtcTicket, error) {
	var ticket RtcTicket
	reject := func() (RtcTicket, error) {
		return RtcTicket{}, Fail("unauthorized", "Invalid or expired direct ticket")
	}
	if len(pub) != ed25519.PublicKeySize || len(raw) > 4096 {
		return reject()
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 2 {
		return reject()
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return reject()
	}
	if !ed25519.Verify(pub, []byte(parts[0]), sig) {
		return reject()
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return reject()
	}
	if err = Decode(payload, &ticket); err != nil {
		return reject()
	}
	if err = ticket.validate(now); err != nil {
		return reject()
	}
	return ticket, nil
}

func (t RtcTicket) validate(now time.Time) error {
	if t.Domain != ticketDomain || !ValidID(t.HostID) || !ValidID(t.UserID) || !ValidID(t.PCID) || !ValidID(t.ID) {
		return Fail("invalid_argument", "Invalid ticket identity")
	}
	if t.CallerHostID != "" && !ValidID(t.CallerHostID) {
		return Fail("invalid_argument", "Invalid caller host identity")
	}
	if t.ConnectionID != "" && !ValidID(t.ConnectionID) {
		return Fail("invalid_argument", "Invalid connection identity")
	}
	if t.SessionID != "" && !ValidID(t.SessionID) {
		return Fail("invalid_argument", "Invalid conversation identity")
	}
	if t.AgentID != "" && !ValidID(t.AgentID) {
		return Fail("invalid_argument", "Invalid agent identity")
	}
	fp, err := NormalizeFingerprint(t.Fingerprint)
	if err != nil || !bytes.Equal([]byte(fp), []byte(t.Fingerprint)) {
		return Fail("invalid_argument", "Invalid fingerprint")
	}
	n := now.Unix()
	if t.IssuedAt > n+5 || t.ExpiresAt <= n || t.ExpiresAt <= t.IssuedAt || t.ExpiresAt-t.IssuedAt > int64(RtcTicketAdmissionTTL/time.Second) || t.LeaseUntil < t.ExpiresAt || t.LeaseUntil-t.IssuedAt > int64(RtcAuthorizationLease/time.Second) {
		return Fail("unauthorized", "Invalid ticket lifetime")
	}
	return nil
}
