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

// Result 是 Ensure 结果；凭证本体不回显（已写入 config.yaml）。
type Result struct {
	HostID string `json:"host_id"`
	Reused bool   `json:"reused"`
}

const (
	clientType = "app"
	// DefaultIssueTTLSeconds 是 ttl_seconds=0 时客户端使用的 10 年默认期限。
	DefaultIssueTTLSeconds int64 = protocol.DefaultIssueTTLSeconds
)

// Ensure 先通过 /api/link/ensure 注册/复用顶级 Host，再按需通过 /api/link/issue 获取稳定 Key。
// 日常本地已有归属同一 Host 的 Credential 时不重复 Issue；缺失或归属变化时才 Issue。
// access token 只走请求头，不落盘、不进日志，也不进入 issue body。
func Ensure(ctx context.Context, platformHost, accessToken string) (*Result, error) {
	return ensure(ctx, platformHost, accessToken, false)
}

// Refresh 供平台已明确拒绝本地凭证（过期或 Reset）的恢复路径使用：Ensure 后强制 Issue 一次。
func Refresh(ctx context.Context, platformHost, accessToken string) (*Result, error) {
	return ensure(ctx, platformHost, accessToken, true)
}

func ensure(ctx context.Context, platformHost, accessToken string, forceIssue bool) (*Result, error) {
	if strings.TrimSpace(accessToken) == "" {
		return nil, errors.New("缺少会话凭据（access token）")
	}
	uuid, err := deviceUUID()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var ensured struct {
		HostID  string `json:"host_id"`
		HostRef string `json:"host_ref"`
		UID     string `json:"uid"`
	}
	if err := postSessionAPI(ctx, platformHost, accessToken, "/api/link/ensure", map[string]any{
		"device_uuid": uuid, "name": clientName(), "type": clientType,
		"os": runtime.GOOS, "parent_host_id": "",
	}, &ensured); err != nil {
		return nil, err
	}
	if ensured.HostID == "" || ensured.UID == "" {
		return nil, errors.New("ensure: response missing host_id or uid")
	}
	current, currentErr := protocol.ParseDeviceCredential(Current())
	if !forceIssue && currentErr == nil && current.HostID == ensured.HostID && current.UID == ensured.UID &&
		!current.ExpiresAt.IsZero() && time.Now().Before(current.ExpiresAt) {
		return &Result{HostID: current.HostID, Reused: true}, nil
	}
	ttlSeconds := DefaultIssueTTLSeconds
	if currentErr == nil && current.TTLSeconds > 0 {
		ttlSeconds = current.TTLSeconds
	}

	var issued struct {
		HostID     string `json:"host_id"`
		Credential string `json:"credential"`
	}
	if err := postSessionAPI(ctx, platformHost, accessToken, "/api/link/issue", map[string]any{
		"host_id": ensured.HostID, "ttl_seconds": ttlSeconds,
	}, &issued); err != nil {
		return nil, err
	}
	if issued.HostID != "" && issued.HostID != ensured.HostID {
		return nil, fmt.Errorf("issue: host_id 归属不符（%s != %s）", issued.HostID, ensured.HostID)
	}
	cur, err := protocol.ParseDeviceCredential(issued.Credential)
	if err != nil {
		return nil, err
	}
	if cur.HostID != ensured.HostID || cur.UID != ensured.UID {
		return nil, fmt.Errorf("issue 返回的凭证归属不符（host_id=%s）", cur.HostID)
	}
	if cur.ExpiresAt.IsZero() || !time.Now().Before(cur.ExpiresAt) {
		return nil, fmt.Errorf("issue 返回的凭证缺少有效 exp")
	}
	if err := save(ensured.HostID + "." + cur.Credential); err != nil {
		return nil, err
	}
	return &Result{HostID: ensured.HostID}, nil
}

// EnsureHostOnly 仅调用 /api/link/ensure 取得常驻 host_id（不 Issue 静态 Key，不写 config.yaml）。
// 供登录态 Desktop 使用 Cookie 会话直连 NATS 时解析稳定的宿主身份。
func EnsureHostOnly(ctx context.Context, platformHost, accessToken, deviceType string) (hostID, uid string, err error) {
	uuid, err := deviceUUID()
	if err != nil {
		return "", "", err
	}
	if deviceType == "" {
		deviceType = "app"
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var ensured struct {
		HostID string `json:"host_id"`
		UID    string `json:"uid"`
	}
	if err := postSessionAPI(ctx, platformHost, accessToken, "/api/link/ensure", map[string]any{
		"device_uuid": uuid, "name": clientName(), "type": deviceType,
		"os": runtime.GOOS, "parent_host_id": "",
	}, &ensured); err != nil {
		return "", "", err
	}
	if ensured.HostID == "" || ensured.UID == "" {
		return "", "", errors.New("ensure: response missing host_id or uid")
	}
	return ensured.HostID, ensured.UID, nil
}

func postSessionAPI(ctx context.Context, platformHost, accessToken, path string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	url := strings.TrimRight(platformHost, "/") + path
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+accessToken)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s: HTTP %d: %s", strings.TrimPrefix(path, "/api/link/"), resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return err
	}
	return nil
}

// DeviceUUID 是本安装实例幂等参考（不是身份也不是凭证）：落盘一次。
func DeviceUUID() (string, error) { return deviceUUID() }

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
