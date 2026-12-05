// identity.go — 静态设备凭证的连接身份解析。
//
// pod 只认一种认证形态：vbase 静态设备凭证 <36位host_id>.<四段credential>
// （ensure 从登录会话派生签发，或设备页手工创建）。前 3 段 JWT 用于 NATS CONNECT
// 与 HTTP Bearer，第 4 段 client_secret 只在本地派生 K_tool / RTC 票据，绝不出设备。
package host

import (
	"context"
	"fmt"
	"strings"

	"github.com/veypi/aic-pod/protocol"
)

// TokenProvider 返回普通 HTTP 使用的凭证（cloud FS 等面）。
type TokenProvider func(context.Context) (string, error)

// connectionIdentity 是设备凭证解析出的稳定连接身份。
type connectionIdentity struct {
	hostID    string
	uid       string
	credVer   uint64
	authToken string // 前 3 段 JWT
	secret    string // 第 4 段 client_secret（HKDF 根）
	kTool     string
}

// identityFromOptions 解析静态设备凭证。
func identityFromOptions(opts Options) (connectionIdentity, error) {
	if strings.TrimSpace(opts.Key) == "" {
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
}

// bearerToken 返回普通 HTTP 使用的凭证前 3 段 JWT。
func (c *Client) bearerToken(context.Context) (string, error) {
	if c.authToken == "" {
		return "", fmt.Errorf("device credential is not configured")
	}
	return c.authToken, nil
}

// natsTokenHandler 是 nats.TokenHandler 的适配器：静态凭证不需要动态取 token。
func (c *Client) natsTokenHandler() string { return c.authToken }

// staticTokenProvider 给 cloud FS 用的固定凭证 provider。
func staticTokenProvider(token string) TokenProvider {
	return func(context.Context) (string, error) {
		if token == "" {
			return "", fmt.Errorf("device credential is not configured")
		}
		return token, nil
	}
}
