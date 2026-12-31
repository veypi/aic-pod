package host

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
)

// 协议版本门禁探测：NATS broker 会把 auth callout 自定义拒连文案统一抹成
// "Authorization Violation"，客户端拿不到具体拒因。故在被拒鉴权后查询公开端点
// GET /api/link/protocol 拿到服务端最低协议版本，在本地按数值比较 client >= min，
// 低于要求则进入终态升级提示（不再无意义重连），与客户端主动报错口径一致。

const protocolInfoPath = "/api/link/protocol"

func resolveProtocolInfoURL(hostURL string) string {
	return strings.TrimSuffix(resolveTimeURL(hostURL), timePath) + protocolInfoPath
}

func fetchServerMinProtocol(hostURL string) (string, error) {
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get(resolveProtocolInfoURL(hostURL))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("protocol endpoint status %d", resp.StatusCode)
	}
	var body struct {
		MinProtocolVersion string `json:"min_protocol_version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body); err != nil {
		return "", fmt.Errorf("protocol endpoint response: %w", err)
	}
	if !protocol.IsProtocolVersionLabel(body.MinProtocolVersion) {
		return "", fmt.Errorf("protocol endpoint invalid min_protocol_version %q", body.MinProtocolVersion)
	}
	return body.MinProtocolVersion, nil
}

// fetchRTCTicketPublicKey 从公开 GET /api/link/protocol 读取平台 Ed25519 票据验签公钥（base64url 32 字节）。
func fetchRTCTicketPublicKey(endpoint string) (ed25519.PublicKey, error) {
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get(endpoint)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("protocol endpoint status %d", resp.StatusCode)
	}
	var body struct {
		RTCTicketPubKey string `json:"rtc_ticket_pubkey"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body); err != nil {
		return nil, fmt.Errorf("protocol endpoint response: %w", err)
	}
	pub, err := base64.RawURLEncoding.DecodeString(body.RTCTicketPubKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("protocol endpoint invalid rtc_ticket_pubkey")
	}
	return ed25519.PublicKey(pub), nil
}
