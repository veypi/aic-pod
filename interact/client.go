// Package interact 是 CLI 交互层内核：平台 AI 能力面的会话客户端 + Bubble Tea 内联终端 TUI。
//
// 与执行层正交：只依赖共享内核 core/cfg、core/protocol，不引用 exec/host、exec/execution；
// 不做本地执行、不转发本地命令、不展示执行层状态。本地执行由执行层承担，
// 平台侧 AI 自己把命令下发到执行层。
package interact

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
)

const (
	agentsPath   = "/api/ai/agents"
	sessionsPath = "/api/ai/sessions"
)

// Client 用设备凭据（前 3 段 JWT 当 Bearer）访问平台 AI 能力面。
type Client struct {
	BaseURL   string
	AuthToken string
	HTTP      *http.Client
}

// NewClient 从平台地址与设备凭证构造客户端；凭证非法直接报错（fail fast）。
func NewClient(platformHost, key string) (*Client, error) {
	cred, err := protocol.ParseDeviceCredential(key)
	if err != nil {
		return nil, err
	}
	return &Client{
		BaseURL:   strings.TrimRight(platformHost, "/"),
		AuthToken: cred.AuthToken,
		// 流式请求不能有整体超时；非流式请求各自带 30s context 超时。
		HTTP: &http.Client{},
	}, nil
}

// Agent 是 /api/ai/agents 的列表项（只取交互层需要的字段）。
type Agent struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Model  string `json:"model"`
}

// Session 是 /api/ai/sessions 的列表项。
type Session struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	AgentID   string `json:"agent_id"`
	UpdatedAt string `json:"updated_at"`
}

// APIError 是平台返回的非 2xx。
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("platform: HTTP %d: %s", e.Status, strings.TrimSpace(e.Body))
}

// Hint 把平台错误翻成用户可执行的提示。
func (e *APIError) Hint() string {
	switch e.Status {
	case 401:
		return "设备凭证无效或已过期：请重新 aic bind（设备页重新生成密钥）"
	case 403:
		return "设备凭证尚未开通 AI 能力接口（/api/ai、/api/llm_proxy）"
	default:
		return ""
	}
}

func (c *Client) newRequest(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.AuthToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	return req, nil
}

// doJSON 非流式调用：30s 超时。
func (c *Client) doJSON(ctx context.Context, method, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := c.newRequest(ctx, method, path, body)
	if err != nil {
		return err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &APIError{Status: resp.StatusCode, Body: string(b)}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ListAgents 列可用 agent（我的 + 平台公共）。
func (c *Client) ListAgents(ctx context.Context) ([]Agent, error) {
	var resp struct {
		Items []Agent `json:"items"`
	}
	if err := c.doJSON(ctx, http.MethodGet, agentsPath+"?page=1&size=100", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// ListSessions 列最近会话（/sessions 命令用）。
func (c *Client) ListSessions(ctx context.Context) ([]Session, error) {
	var resp struct {
		Items []Session `json:"items"`
	}
	if err := c.doJSON(ctx, http.MethodGet, sessionsPath+"?page=1&size=20", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// StopSession 停止会话（Ctrl-C 运行中语义）。
func (c *Client) StopSession(ctx context.Context, sessionID string) error {
	return c.doJSON(ctx, http.MethodPost, sessionsPath+"/"+sessionID+"/stop", map[string]any{}, nil)
}

// InputItem 是提交输入项（与平台 SubmitInputItem 对齐）。
type InputItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// SubmitRequest 是 /api/ai/sessions 的提交体（与平台 SubmitReq 对齐）。
type SubmitRequest struct {
	SessionID string      `json:"session_id,omitempty"`
	AgentID   string      `json:"agent_id,omitempty"`
	Model     string      `json:"model,omitempty"`
	Input     []InputItem `json:"input"`
}

// SubmitStream 提交并返回 SSE 事件流；ctx 取消即断流（不自动重发）。
func (c *Client) SubmitStream(ctx context.Context, req SubmitRequest) (<-chan Event, error) {
	body := struct {
		SubmitRequest
		Stream bool `json:"stream"`
	}{SubmitRequest: req, Stream: true}
	r, err := c.newRequest(ctx, http.MethodPost, sessionsPath, body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Accept", "text/event-stream")
	resp, err := c.HTTP.Do(r)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &APIError{Status: resp.StatusCode, Body: string(b)}
	}
	events := make(chan Event, 16)
	go func() {
		defer resp.Body.Close()
		readSSE(resp.Body, events) // channel 由 readSSE 关闭
	}()
	return events, nil
}
