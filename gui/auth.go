package gui

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/creds"
)

// authError 是认证失败：Code 是平台业务码（如 40104 凭据错误），Status 是 HTTP 状态，
// Network 表示请求根本没到平台。
type authError struct {
	Message string
	Code    int
	Status  int
	Network bool
}

func (e *authError) Error() string { return e.Message }

// opaqueCaller 是包内 OPAQUE WASM 的调用面（测试里换假实现）。
// call 走一次桥；release 毁掉桥窗口——密码仪式结束即释放，不把 WASM 运行时留在内存里。
type opaqueCaller interface {
	call(method string, args ...any) (json.RawMessage, error)
	release()
}

// authClient 是原生认证：网络请求与 HttpOnly cookie 都在 Go 侧；密码只进包内 OPAQUE WASM。
type authClient struct {
	web    func() *mygo.Session
	opaque opaqueCaller
}

// platform 返回规范化后的平台地址（保留路径前缀，去掉尾斜杠）。
func platform() (string, error) {
	raw := strings.TrimSpace(cfg.Global.Host)
	if raw == "" {
		return "", errors.New("平台地址不能为空")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", errors.New("平台地址只支持 http/https")
	}
	u.RawQuery, u.Fragment = "", ""
	return strings.TrimRight(u.String(), "/"), nil
}

// platformHost 是 cookie 的域（主机名，不带端口）。
func platformHost() string {
	raw := strings.TrimSpace(cfg.Global.Host)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// request 调平台 API；body 非 nil 时按 JSON 发。失败返回 *authError（带平台业务码）。
func (a *authClient) request(ctx context.Context, method, path string, body any, bearer, cookie string) (*http.Response, error) {
	base, err := platform()
	if err != nil {
		return nil, err
	}
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", originOf(base))
	// 平台按 User-Agent 命名设备来源；显式声明桌面端身份。
	req.Header.Set("User-Agent", "aic-pod-desktop ("+runtime.GOOS+")")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, &authError{Message: "平台请求失败：" + err.Error(), Network: true}
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, httpAuthError(resp)
	}
	return resp, nil
}

// httpAuthError 把失败响应整理成 authError（平台错误体：{message, code} 或 {error:{message, code}}）。
func httpAuthError(resp *http.Response) *authError {
	text, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var payload struct {
		Message string          `json:"message"`
		Code    int             `json:"code"`
		Error   json.RawMessage `json:"error"`
	}
	_ = json.Unmarshal(text, &payload)
	msg, code := payload.Message, payload.Code
	if msg == "" && len(payload.Error) > 0 {
		var inner struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
		}
		if json.Unmarshal(payload.Error, &inner) == nil {
			if inner.Message != "" {
				msg = inner.Message
			}
			if inner.Code != 0 {
				code = inner.Code
			}
		}
	}
	if msg == "" {
		msg = fmt.Sprintf("服务返回 %d", resp.StatusCode)
	}
	return &authError{Message: msg, Code: code, Status: resp.StatusCode}
}

func (a *authClient) post(ctx context.Context, path string, body any, bearer, cookie string) ([]byte, error) {
	resp, err := a.request(ctx, http.MethodPost, path, body, bearer, cookie)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

func (a *authClient) get(ctx context.Context, path string) ([]byte, error) {
	resp, err := a.request(ctx, http.MethodGet, path, nil, "", "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

// ---- 会话 token：只认 HttpOnly 的 access + refresh，且同属一个用户 ----

// sessionTokens 是登录 / 刷新响应里的会话。
type sessionTokens struct {
	Access  string
	Refresh string
	UID     string
	Cookies []mygo.Cookie
}

var uidPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func tokensFromResponse(resp *http.Response, body []byte) (*sessionTokens, error) {
	set := resp.Cookies()
	access := pickToken(set, "access")
	refresh := pickToken(set, "refresh")
	if access == nil || refresh == nil || access.Value == "" || refresh.Value == "" || !access.HttpOnly || !refresh.HttpOnly {
		return nil, errors.New("登录响应缺少 HttpOnly 会话凭证")
	}
	if t, _ := jwtClaim(access.Value, "type"); t != "access" {
		return nil, errors.New("登录响应不是动态 Web access token")
	}
	uid, err := tokenUID(access.Value)
	if err != nil {
		return nil, err
	}
	if t, _ := jwtClaim(refresh.Value, "type"); t != "refresh" {
		return nil, errors.New("登录响应不是 refresh token")
	}
	if other, err := tokenUID(refresh.Value); err != nil || other != uid {
		return nil, errors.New("登录响应的 refresh token 与用户身份不一致")
	}
	var payload struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	_ = json.Unmarshal(body, &payload)
	if payload.User.ID != "" && payload.User.ID != uid {
		return nil, errors.New("登录用户与访问凭证不一致")
	}
	host := platformHost()
	cookies := make([]mygo.Cookie, 0, len(set))
	for _, c := range set {
		cookies = append(cookies, toMygoCookie(c, host))
	}
	return &sessionTokens{Access: access.Value, Refresh: refresh.Value, UID: uid, Cookies: cookies}, nil
}

// pickToken 先按名字后缀找（vb_access / vb_refresh，前缀可配），再按 JWT 的 type 找。
func pickToken(cookies []*http.Cookie, typ string) *http.Cookie {
	for _, c := range cookies {
		if strings.HasSuffix(strings.ToLower(c.Name), typ) {
			return c
		}
	}
	for _, c := range cookies {
		if t, err := jwtClaim(c.Value, "type"); err == nil && t == typ {
			return c
		}
	}
	return nil
}

func toMygoCookie(c *http.Cookie, host string) mygo.Cookie {
	out := mygo.Cookie{
		Name: c.Name, Value: c.Value, Domain: host, Path: "/",
		Secure: c.Secure, HTTPOnly: c.HttpOnly, SameSite: mygo.CookieSameSiteLax,
	}
	if c.Path != "" {
		out.Path = c.Path
	}
	switch {
	case !c.Expires.IsZero():
		out.Expires = c.Expires
	case c.MaxAge > 0:
		out.Expires = time.Now().Add(time.Duration(c.MaxAge) * time.Second)
	case c.MaxAge < 0:
		out.Expires = time.Unix(0, 0) // 立即失效
	}
	switch c.SameSite {
	case http.SameSiteStrictMode:
		out.SameSite = mygo.CookieSameSiteStrict
	case http.SameSiteNoneMode:
		out.SameSite = mygo.CookieSameSiteNone
	}
	return out
}

func decodeJWT(token string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("非法访问凭证")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("非法访问凭证")
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, errors.New("非法访问凭证")
	}
	return claims, nil
}

func jwtClaim(token, key string) (string, error) {
	claims, err := decodeJWT(token)
	if err != nil {
		return "", err
	}
	v, _ := claims[key].(string)
	return v, nil
}

func tokenUID(token string) (string, error) {
	claims, err := decodeJWT(token)
	if err != nil {
		return "", err
	}
	uid, _ := claims["uid"].(string)
	if uid == "" {
		uid, _ = claims["sub"].(string)
	}
	if !uidPattern.MatchString(uid) {
		return "", errors.New("访问凭证缺少有效用户身份")
	}
	return uid, nil
}

// ---- web 会话 ----

// state 读 web 会话里的登录态：access 与 refresh cookie 都在即视为已登录。
func (a *authClient) state() (access, refresh mygo.Cookie, signedIn bool) {
	web := a.web()
	if web == nil {
		return
	}
	if _, err := platform(); err != nil {
		return
	}
	cookies, err := web.Cookies.List(mygo.CookieFilter{})
	if err != nil {
		return
	}
	return pickSession(cookies, platformHost())
}

// pickSession 按域与名字后缀挑出会话 cookie（access / refresh）。
// 不能按站点根 URL 过滤：refresh cookie 的 Path 往往只覆盖刷新接口，那样列不出来。
func pickSession(cookies []mygo.Cookie, host string) (access, refresh mygo.Cookie, signedIn bool) {
	for _, c := range cookies {
		if d := strings.TrimPrefix(c.Domain, "."); d != "" && !strings.EqualFold(d, host) {
			continue // 别的平台（换过服务器 / 多实例）的同名 cookie 不算
		}
		switch {
		case strings.HasSuffix(strings.ToLower(c.Name), "access"):
			access = c
		case strings.HasSuffix(strings.ToLower(c.Name), "refresh"):
			refresh = c
		}
	}
	return access, refresh, access.Value != "" && refresh.Value != ""
}

func (a *authClient) signedIn() bool {
	_, _, ok := a.state()
	return ok
}

// uid 是当前登录用户（未登录为空）。
func (a *authClient) uid() string {
	access, _, ok := a.state()
	if !ok {
		return ""
	}
	uid, _ := tokenUID(access.Value)
	return uid
}

// apply 把登录 / 刷新得到的 cookie 写进 web 会话。
func (a *authClient) apply(tokens *sessionTokens) error {
	web := a.web()
	if web == nil {
		return errors.New("会话未就绪")
	}
	for _, c := range tokens.Cookies {
		if err := web.Cookies.Set(c); err != nil {
			return err
		}
	}
	return nil
}

// ---- 登录 / 刷新 / 登出 ----

// clientFields 是登录请求里的客户端身份（平台按它登记设备来源）。
func clientFields() (map[string]any, error) {
	uuid, err := creds.DeviceUUID()
	if err != nil {
		return nil, err
	}
	name, _ := os.Hostname()
	return map[string]any{
		"client_id": uuid, "client_name": name, "client_type": "app", "client_os": runtime.GOOS,
	}, nil
}

// opaqueStep 把 OPAQUE WASM 返回的 JSON 解成几个字符串字段；缺任何一项都算协议失败。
func opaqueStep(raw json.RawMessage, keys ...string) ([]string, error) {
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, errors.New("OPAQUE 响应无法解析")
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		if m[k] == "" {
			return nil, errors.New("OPAQUE 响应缺少 " + k)
		}
		out[i] = m[k]
	}
	return out, nil
}

// ceremony 是平台对 OPAQUE begin 的回应。
type ceremony struct {
	CeremonyID string `json:"ceremony_id"`
	Message    string `json:"message"`
}

func parseCeremony(body []byte) (ceremony, error) {
	var c ceremony
	if err := json.Unmarshal(body, &c); err != nil || c.CeremonyID == "" || c.Message == "" {
		return c, errors.New("平台未返回 OPAQUE 挑战")
	}
	return c, nil
}

// establish 发登录 / 注册的收尾请求：只认 HttpOnly 的 access + refresh，成功后写进 web 会话。
func (a *authClient) establish(ctx context.Context, path string, body map[string]any) error {
	resp, err := a.request(ctx, http.MethodPost, path, body, "", "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	tokens, err := tokensFromResponse(resp, raw)
	if err != nil {
		return err
	}
	return a.apply(tokens)
}

// loginPassword 走 OPAQUE：密码只进包内 WASM，Go 侧只收发 OPAQUE 消息与会话 cookie。
func (a *authClient) loginPassword(ctx context.Context, username, password string) error {
	// 仪式（loginInit/loginFinish）一结束就毁掉桥窗口：Go 的 WASM 运行时在 renderer
	// 进程里常驻 160+ MB（实测 mac 163 MB / win 165 MB），仪式外留着纯浪费。
	// 下次登录重新装载（opaqueBridge.load 懒加载）。
	defer a.opaque.release()
	first, err := a.opaque.call("loginInit", password)
	if err != nil {
		return err
	}
	init, err := opaqueStep(first, "id", "message")
	if err != nil {
		return err
	}
	fields, err := clientFields()
	if err != nil {
		return err
	}
	body := map[string]any{"username": username, "message": init[1]}
	maps.Copy(body, fields)
	begin, err := a.post(ctx, "/vb/api/auth/password/login/begin", body, "", "")
	if err != nil {
		return err
	}
	challenge, err := parseCeremony(begin)
	if err != nil {
		return err
	}
	final, err := a.opaque.call("loginFinish", init[0], challenge.Message)
	if err != nil {
		return err
	}
	fin, err := opaqueStep(final, "message")
	if err != nil {
		return err
	}
	return a.establish(ctx, "/vb/api/auth/password/login/finish",
		map[string]any{"ceremony_id": challenge.CeremonyID, "message": fin[0]})
}

// sendCode 请求平台给邮箱 / 手机发验证码（kind: email|sms；purpose: login|register）。
func (a *authClient) sendCode(ctx context.Context, kind, target, purpose string) error {
	_, err := a.post(ctx, "/vb/api/verification/send",
		map[string]any{"type": kind, "target": target, "purpose": purpose}, "", "")
	return err
}

// loginCode 验证码登录。
func (a *authClient) loginCode(ctx context.Context, kind, target, code string) error {
	fields, err := clientFields()
	if err != nil {
		return err
	}
	body := map[string]any{"type": kind, "target": target, "code": code}
	maps.Copy(body, fields)
	return a.establish(ctx, "/vb/api/auth/login/code", body)
}

// registration 是注册表单。
type registration struct {
	Username  string
	Password  string
	Email     string
	EmailCode string
	Phone     string
	PhoneCode string
}

// register 走 OPAQUE 注册：密码只进包内 WASM，Go 侧只收发 OPAQUE 消息与资料。
func (a *authClient) register(ctx context.Context, in registration) error {
	// 同 loginPassword：仪式结束即毁掉桥窗口。
	defer a.opaque.release()
	first, err := a.opaque.call("registrationInit", in.Password)
	if err != nil {
		return err
	}
	init, err := opaqueStep(first, "id", "message")
	if err != nil {
		return err
	}
	fields, err := clientFields()
	if err != nil {
		return err
	}
	body := map[string]any{"username": in.Username, "message": init[1]}
	maps.Copy(body, fields)
	if in.Email != "" {
		body["email"], body["email_code"] = in.Email, in.EmailCode
	}
	if in.Phone != "" {
		body["phone"], body["phone_code"] = in.Phone, in.PhoneCode
	}
	begin, err := a.post(ctx, "/vb/api/auth/password/register/begin", body, "", "")
	if err != nil {
		return err
	}
	challenge, err := parseCeremony(begin)
	if err != nil {
		return err
	}
	final, err := a.opaque.call("registrationFinalize", init[0], challenge.Message)
	if err != nil {
		return err
	}
	fin, err := opaqueStep(final, "message")
	if err != nil {
		return err
	}
	return a.establish(ctx, "/vb/api/auth/password/register/finish",
		map[string]any{"ceremony_id": challenge.CeremonyID, "message": fin[0]})
}

// authText 把认证错误翻成界面文案：网络不通、平台业务码有文案就用文案，否则用服务端原文。
func authText(err error, t func(string) string) string {
	var ae *authError
	if errors.As(err, &ae) {
		if ae.Network {
			return t("native.network_error")
		}
		if ae.Code != 0 {
			if key := "error." + strconv.Itoa(ae.Code); t(key) != key {
				return t(key)
			}
		}
	}
	return err.Error()
}

// refresh 用 refresh cookie 换新会话，并把新 cookie 写回 web 会话。
func (a *authClient) refresh(ctx context.Context) error {
	_, refresh, ok := a.state()
	if !ok {
		return &authError{Message: "未登录", Status: http.StatusUnauthorized}
	}
	before, err := tokenUID(refresh.Value)
	if err != nil {
		return err
	}
	resp, err := a.request(ctx, http.MethodPost, "/vb/api/auth/refresh", map[string]any{}, "", refresh.Name+"="+refresh.Value)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	tokens, err := tokensFromResponse(resp, body)
	if err != nil {
		return err
	}
	if tokens.UID != before {
		return errors.New("刷新后账户发生变化，已停止连接")
	}
	return a.apply(tokens)
}

// signOut 清掉 web 会话里的登录 cookie；远端登出由页面自己完成，这里只尽力补一刀。
func (a *authClient) signOut(ctx context.Context) {
	web := a.web()
	if web == nil {
		return
	}
	access, refresh, _ := a.state()
	if access.Value != "" {
		_, _ = a.post(ctx, "/vb/api/auth/logout", map[string]any{}, access.Value, "")
	}
	host := platformHost()
	for _, c := range []mygo.Cookie{access, refresh} {
		if c.Name == "" {
			continue
		}
		_ = web.Cookies.Delete(mygo.Cookie{Name: c.Name, Domain: host, Path: c.Path})
	}
}

// ---- 三方登录 ----

type provider struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Icon string `json:"icon"`
}

// providers 是已启用的三方登录提供商（登录页只展示这些）。
func (a *authClient) providers(ctx context.Context) ([]provider, error) {
	body, err := a.get(ctx, "/vb/api/oauth/providers/public?client_type=web")
	if err != nil {
		return nil, err
	}
	var payload struct {
		Items []provider `json:"items"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	out := make([]provider, 0, len(payload.Items))
	for _, p := range payload.Items {
		if p.Code != "" {
			if p.Name == "" {
				p.Name = p.Code
			}
			out = append(out, p)
		}
	}
	return out, nil
}

// thirdPartyURL 取三方授权地址：授权在应用内窗口完成，回调落在平台侧，
// 会话 cookie 直接进同一个 web 会话。
func (a *authClient) thirdPartyURL(ctx context.Context, code string) (string, error) {
	uuid, err := creds.DeviceUUID()
	if err != nil {
		return "", err
	}
	name, _ := os.Hostname()
	q := url.Values{"provider": {code}, "client_type": {"web"}}
	q.Set("login_client_id", uuid)
	q.Set("login_client_name", name)
	q.Set("login_client_type", "app")
	q.Set("login_client_os", runtime.GOOS)
	// 授权+登录成功后平台的回跳地址（服务端必填，同 web 端默认 /）：授权窗导航回平台
	// 首页时 thirdParty 据此关窗进工作区。
	q.Set("redirect", "/")
	body, err := a.get(ctx, "/vb/api/auth/authorize/thirdparty?"+q.Encode())
	if err != nil {
		return "", err
	}
	var payload struct {
		AuthURL string `json:"auth_url"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.AuthURL == "" {
		return "", errors.New("服务端未返回授权地址")
	}
	return payload.AuthURL, nil
}
