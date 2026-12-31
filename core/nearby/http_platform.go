package nearby

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HTTPPlatform 用当前登录 access token 调 ensure / issue。
// 它不知道设备来自进程内、BLE 还是其他发现方式；Transport 和 Channel 永远接触不到登录 token。
type HTTPPlatform struct {
	Origin      string
	AccessToken func(context.Context) (string, error)
	Client      *http.Client
}

func (p *HTTPPlatform) EnsureDevice(ctx context.Context, request EnsureRequest) (*DeviceConnection, error) {
	var response DeviceConnection
	if err := p.do(ctx, "/api/link/ensure", "device ensure", request, &response); err != nil {
		return nil, err
	}
	return &response, nil
}

func (p *HTTPPlatform) IssueDeviceCredential(ctx context.Context, request IssueRequest) (*IssuedCredential, error) {
	var response IssuedCredential
	if err := p.do(ctx, "/api/link/issue", "device issue", request, &response); err != nil {
		return nil, err
	}
	return &response, nil
}

func (p *HTTPPlatform) do(ctx context.Context, path, op string, body, response any) error {
	origin := strings.TrimSuffix(strings.TrimSpace(p.Origin), "/")
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("invalid nearby platform origin")
	}
	if p.AccessToken == nil {
		return fmt.Errorf("platform access token provider is required")
	}
	token, err := p.AccessToken(ctx)
	if err != nil {
		return err
	}
	if token == "" {
		return fmt.Errorf("platform access token is empty")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", parsed.Scheme+"://"+parsed.Host)
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var payload struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &payload)
		if payload.Message == "" {
			payload.Message = resp.Status
		}
		return fmt.Errorf("%s failed (%d): %s", op, resp.StatusCode, payload.Message)
	}
	if err = json.Unmarshal(data, response); err != nil {
		return fmt.Errorf("decode %s response: %w", op, err)
	}
	return nil
}
