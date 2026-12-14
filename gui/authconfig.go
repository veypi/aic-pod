package gui

import (
	"context"
	"encoding/json"
	"slices"
)

// authConfig 是登录页用到的平台开关（/vb/api/config 的 values.vb）。
type authConfig struct {
	PasswordLogin bool
	EmailCode     bool
	SmsCode       bool
	Registration  bool
	RequireEmail  bool
	RequirePhone  bool
}

// codeLogin 报告是否提供验证码登录。
func (c authConfig) codeLogin() bool { return c.EmailCode || c.SmsCode }

// fetchConfig 读平台公共配置：登录方式、注册开关与协议地址。
func (a *authClient) fetchConfig(ctx context.Context) (authConfig, []legalDoc, error) {
	var c authConfig
	body, err := a.get(ctx, "/vb/api/config")
	if err != nil {
		return c, nil, err
	}
	var payload struct {
		Values struct {
			VB map[string]json.RawMessage `json:"vb"`
		} `json:"values"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return c, nil, err
	}
	vb := payload.Values.VB
	var methods []string
	_ = decodeConfig(vb, "auth.login.methods", &methods)
	_ = decodeConfig(vb, "auth.registration.enabled", &c.Registration)
	_ = decodeConfig(vb, "auth.registration.require_email", &c.RequireEmail)
	_ = decodeConfig(vb, "auth.registration.require_phone", &c.RequirePhone)
	// 渠道开关没配就视为开着（老配置没有这两项），配了才按值。
	emailOn, smsOn := true, true
	if raw, ok := vb["email.enabled"]; ok {
		_ = json.Unmarshal(raw, &emailOn)
	}
	if raw, ok := vb["sms.enabled"]; ok {
		_ = json.Unmarshal(raw, &smsOn)
	}
	c.PasswordLogin = len(methods) == 0 || slices.Contains(methods, "password")
	c.EmailCode = emailOn && slices.Contains(methods, "email_code")
	c.SmsCode = smsOn && slices.Contains(methods, "phone_code")
	return c, legalDocsFrom(vb), nil
}

// decodeConfig 解一项配置；键不存在时保持 out 原值。
func decodeConfig(vb map[string]json.RawMessage, key string, out any) error {
	raw, ok := vb[key]
	if !ok {
		return nil
	}
	return json.Unmarshal(raw, out)
}
