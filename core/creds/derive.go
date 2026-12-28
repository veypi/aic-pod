package creds

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/protocol"
)

// Result 是派生结果；凭证本体不回显（已写入 config.yaml）。
type Result struct {
	HostID string `json:"host_id"`
	Reused bool   `json:"reused"`
}

// clientType 是本端自报的客户端类型（只用于展示与统计，服务端不做枚举校验）。
const clientType = "app"

// Derive 用登录会话的 access token 统一 ensure 自动派生设备凭证并落盘。access token 只走请求头，
// 不落盘、不进日志。
//
// 幂等：只出示本地现有凭证的前三段 JWT，服务端确认仍有效则 reused（不换代、
// 不换 secret，否则运行中的设备会因 K_tool 双端失配而验签失败）；档案不存在/
// 已撤销/已换代时服务端照常签发新凭证。reused 时本地凭证必须仍在且归属一致。
func Derive(ctx context.Context, platformHost, accessToken string) (*Result, error) {
	if strings.TrimSpace(accessToken) == "" {
		return nil, errors.New("缺少会话凭据（access token）")
	}
	uuid, err := deviceUUID()
	if err != nil {
		return nil, err
	}
	authToken := ""
	if current, err := protocol.ParseDeviceCredential(Current()); err == nil {
		authToken = current.AuthToken
	}
	body, err := json.Marshal(map[string]string{
		"device_uuid": uuid,
		"client_id":   uuid + ":" + clientType,
		"client_name": clientName(),
		"client_type": clientType,
		"client_os":   runtime.GOOS,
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
	r.Header.Set("Authorization", "Bearer "+accessToken)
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
		cur, err := protocol.ParseDeviceCredential(Current())
		if err != nil || cur.HostID != payload.HostID {
			return nil, fmt.Errorf("服务端复用的设备凭证与本地配置不一致（host_id=%s）", payload.HostID)
		}
		return &Result{HostID: payload.HostID, Reused: true}, nil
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
	return &Result{HostID: payload.HostID}, nil
}

// DeviceUUID 是首次派生的创建参考（不是身份也不是凭证）：落盘一次，
// 之后同一接入点复用同一行设备。原生登录也用它声明登录来源。
func DeviceUUID() (string, error) { return deviceUUID() }

// deviceUUID 是首次派生的创建参考（不是身份也不是凭证）：落盘一次，
// 之后同一接入点复用同一行设备。
func deviceUUID() (string, error) {
	dir, err := cfg.StateDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "device-uuid")
	if b, err := os.ReadFile(p); err == nil {
		if v := strings.TrimSpace(string(b)); v != "" {
			return v, nil
		}
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	v := fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(v+"\n"), 0o600); err != nil {
		return "", err
	}
	return v, nil
}

func clientName() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "desktop"
}
