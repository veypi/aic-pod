// identity.go — 客户端连接身份解析（静态设备 Key 或登录会话 Session ticket）。
//
// 静态 Key 模式：vbase 静态设备凭证 <host_id>.<四段 credential>，前 3 段 JWT 用于
// NATS CONNECT 与 HTTP Bearer，第 4 段 client_secret 只在本地派生 K_tool，NATS 工具信封强制 HMAC。
// 会话模式（Cookie / access token 换签发的 NATS ticket）：由平台票据绑定 host_id，
// tools.req 只允许平台发布，免 HMAC 验签；NATS CONNECT token 每次连接/重连动态拉取。
package host

import (
	"context"
	"fmt"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
)

// TokenProvider 返回普通 HTTP 使用的凭证（cloud FS 等面）。
type TokenProvider func(context.Context) (string, error)

// SessionAuth 登录会话模式的连接参数（无静态 client_secret）。
type SessionAuth struct {
	HostID string
	UID    string
	// NatsToken 返回平台签发的绑定 host_id 的 NATS CONNECT ticket（每次连接/重连调用）。
	NatsToken func(ctx context.Context) (string, error)
	// Bearer 返回调平台 HTTP 接口（direct-tickets / fs 等）用的 access token；nil 时回落 NatsToken。
	Bearer TokenProvider
}

// connectionIdentity 是连接身份解析结果。
type connectionIdentity struct {
	hostID    string
	uid       string
	credVer   uint64
	authToken string
	secret    string // 仅静态 Key：client_secret（HKDF 根）
	kTool     string
	session   bool
	natsToken func(context.Context) (string, error)
	bearer    TokenProvider
}

// identityFromOptions 解析连接身份（Session 优先；否则静态 Key）。
func identityFromOptions(opts Options) (connectionIdentity, error) {
	if opts.Session != nil {
		s := opts.Session
		if !protocol.ValidID(s.HostID) || !protocol.ValidID(s.UID) || s.NatsToken == nil {
			return connectionIdentity{}, fmt.Errorf("invalid session connection identity")
		}
		return connectionIdentity{
			hostID: s.HostID, uid: s.UID, session: true,
			natsToken: s.NatsToken, bearer: s.Bearer,
		}, nil
	}
	if opts.Key == "" || len(opts.Key) == 0 {
		return connectionIdentity{}, fmt.Errorf("device credential is required")
	}
	dc, err := protocol.ParseDeviceCredential(opts.Key)
	if err != nil {
		return connectionIdentity{}, fmt.Errorf("invalid device credential: %w", err)
	}
	kTool, err := protocol.DeriveKTool(dc.Secret, dc.HostID)
	if err != nil {
		return connectionIdentity{}, fmt.Errorf("derive device tool key: %w", err)
	}
	return connectionIdentity{
		hostID: dc.HostID, uid: dc.UID, credVer: dc.Ver,
		authToken: dc.AuthToken, secret: dc.Secret, kTool: kTool,
	}, nil
}

func (c *Client) installIdentity(identity connectionIdentity) {
	c.hostID = identity.hostID
	c.uid = identity.uid
	c.credVer = identity.credVer
	c.authToken = identity.authToken
	c.secret = identity.secret
	c.kTool = identity.kTool
	c.allowUnsigned = identity.session
	c.natsTokenFn = identity.natsToken
	c.bearerFn = identity.bearer
}

// bearerToken 返回普通 HTTP 使用的 access token。
func (c *Client) bearerToken(ctx context.Context) (string, error) {
	if c.bearerFn != nil {
		return c.bearerFn(ctx)
	}
	if c.natsTokenFn != nil {
		return c.natsTokenFn(ctx)
	}
	if c.authToken == "" {
		return "", fmt.Errorf("bearer credential is not configured")
	}
	return c.authToken, nil
}

// natsTokenHandler 是 nats.TokenHandler 的适配器：静态模式返回常量，会话模式动态拉取 ticket。
func (c *Client) natsTokenHandler() string {
	if c.natsTokenFn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		tok, err := c.natsTokenFn(ctx)
		if err != nil {
			c.logf("session NATS token refresh failed: %v", err)
			return ""
		}
		return tok
	}
	return c.authToken
}
