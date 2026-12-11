package creds

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
)

// EnsureRequest 是 /api/nc/ensure 的入参（与平台 EnsureReq 对齐）。
// AccessToken 是会话凭据，只走请求头，不落盘、不进日志。
type EnsureRequest struct {
	AccessToken string
	DeviceUUID  string
	ClientID    string
	ClientName  string
	ClientType  string
	ClientOS    string
}

// EnsureResult 是派生结果；**凭证本体不回显**（已写入 config.yaml）。
type EnsureResult struct {
	HostID string `json:"host_id"`
	Reused bool   `json:"reused"`
}

// Ensure 用会话凭据派生设备凭据并写回 config.yaml。
//
// 幂等：只出示本地现有凭证的前三段 JWT，服务端确认仍有效则 reused（不换代、
// 不换 secret，否则运行中的设备会因 K_tool 双端失配而验签失败）；第 4 段签名根
// 永不上 wire。档案不存在/已撤销/已换代时服务端照常签发新凭证。
// reused 时本地凭证必须仍在且归属一致，否则报错。
func Ensure(ctx context.Context, platformHost string, req EnsureRequest) (*EnsureResult, error) {
	if strings.TrimSpace(req.AccessToken) == "" {
		return nil, errors.New("缺少会话凭据（access token）")
	}
	existing := load()
	authToken := ""
	if current, err := protocol.ParseDeviceCredential(existing); err == nil {
		authToken = current.AuthToken
	}
	body, err := json.Marshal(map[string]string{
		"device_uuid": req.DeviceUUID,
		"client_id":   req.ClientID,
		"client_name": req.ClientName,
		"client_type": req.ClientType,
		"client_os":   req.ClientOS,
		"credential":  authToken,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	url := strings.TrimRight(platformHost, "/") + "/api/nc/ensure"
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+req.AccessToken)
	r.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("ensure: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var payload struct {
		HostID     string `json:"host_id"`
		UID        string `json:"uid"`
		Credential string `json:"credential"`
		Reused     bool   `json:"reused"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	if payload.Reused {
		cur, err := protocol.ParseDeviceCredential(existing)
		if err != nil || cur.HostID != payload.HostID {
			return nil, fmt.Errorf("服务端复用的设备凭证与本地配置不一致（host_id=%s）", payload.HostID)
		}
		return &EnsureResult{HostID: payload.HostID, Reused: true}, nil
	}
	cur, err := protocol.ParseDeviceCredential(payload.Credential)
	if err != nil {
		return nil, err
	}
	if cur.HostID != payload.HostID {
		return nil, fmt.Errorf("ensure 返回的凭证归属不符（host_id=%s）", payload.HostID)
	}
	if err := save(payload.Credential); err != nil {
		return nil, err
	}
	return &EnsureResult{HostID: payload.HostID}, nil
}
