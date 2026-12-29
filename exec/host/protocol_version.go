package host

import (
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
// GET /api/nc/protocol 拿到服务端最低协议版本，在本地按数值比较 client >= min，
// 低于要求则进入终态升级提示（不再无意义重连），与客户端主动报错口径一致。

const protocolInfoPath = "/api/nc/protocol"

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
