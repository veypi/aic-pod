package gui

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/core/cfg"
)

const testUID = "0123456789abcdef0123456789abcdef"

func jwt(t *testing.T, claims map[string]any) string {
	t.Helper()
	b, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return "e30." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
}

func accessJWT(t *testing.T, uid string) string {
	t.Helper()
	return jwt(t, map[string]any{"uid": uid, "type": "access", "exp": time.Now().Add(time.Hour).Unix()})
}

func refreshJWT(t *testing.T, uid string) string {
	t.Helper()
	return jwt(t, map[string]any{"uid": uid, "type": "refresh"})
}

func withResponse(cookies ...string) *http.Response {
	h := http.Header{}
	for _, c := range cookies {
		h.Add("Set-Cookie", c)
	}
	return &http.Response{Header: h}
}

func setHost(t *testing.T, host string) {
	t.Helper()
	old := cfg.Global.Host
	cfg.Global.Host = host
	t.Cleanup(func() { cfg.Global.Host = old })
}

func TestTokensFromResponse(t *testing.T) {
	setHost(t, "http://localhost:4002")
	access, refresh := accessJWT(t, testUID), refreshJWT(t, testUID)

	tokens, err := tokensFromResponse(withResponse(
		"vb_access="+access+"; Path=/; HttpOnly; SameSite=Strict; Max-Age=900",
		"vb_refresh="+refresh+"; Path=/vb/api/auth/refresh; HttpOnly; SameSite=Strict; Secure",
		"vb_expires=1700000000; Path=/",
	), []byte(`{"user":{"id":"`+testUID+`"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if tokens.UID != testUID || tokens.Access != access || tokens.Refresh != refresh {
		t.Fatalf("tokens = %+v", tokens)
	}
	if len(tokens.Cookies) != 3 {
		t.Fatalf("cookies = %d, want 3", len(tokens.Cookies))
	}
	byName := map[string]mygo.Cookie{}
	for _, c := range tokens.Cookies {
		byName[c.Name] = c
	}
	if c := byName["vb_access"]; c.Domain != "localhost" || c.Path != "/" || !c.HTTPOnly || c.SameSite != mygo.CookieSameSiteStrict || c.Expires.Before(time.Now()) {
		t.Fatalf("access cookie = %+v", c)
	}
	if c := byName["vb_refresh"]; c.Path != "/vb/api/auth/refresh" || !c.Secure || c.SameSite != mygo.CookieSameSiteStrict {
		t.Fatalf("refresh cookie = %+v", c)
	}
	if c := byName["vb_expires"]; c.HTTPOnly || c.SameSite != mygo.CookieSameSiteLax {
		t.Fatalf("expires cookie = %+v", c)
	}

	// 名字后缀不匹配时按 JWT 的 type 认。
	if _, err := tokensFromResponse(withResponse(
		"a="+access+"; HttpOnly", "b="+refresh+"; HttpOnly",
	), nil); err != nil {
		t.Fatalf("按 type 识别失败：%v", err)
	}

	for name, tc := range map[string]struct {
		cookies []string
		body    []byte
		want    string
	}{
		"refresh 非 HttpOnly": {[]string{"vb_access=" + access + "; HttpOnly", "vb_refresh=" + refresh}, nil, "HttpOnly"},
		"缺 refresh":          {[]string{"vb_access=" + access + "; HttpOnly"}, nil, "HttpOnly"},
		"access 类型不对":        {[]string{"vb_access=" + refreshJWT(t, testUID) + "; HttpOnly", "vb_refresh=" + refresh + "; HttpOnly"}, nil, "access"},
		"refresh 类型不对":       {[]string{"vb_access=" + access + "; HttpOnly", "vb_refresh=" + access + "; HttpOnly"}, nil, "refresh"},
		"两个 token 不同用户":      {[]string{"vb_access=" + access + "; HttpOnly", "vb_refresh=" + refreshJWT(t, "ffffffffffffffffffffffffffffffff") + "; HttpOnly"}, nil, "不一致"},
		"body 用户不符":          {[]string{"vb_access=" + access + "; HttpOnly", "vb_refresh=" + refresh + "; HttpOnly"}, []byte(`{"user":{"id":"ffffffffffffffffffffffffffffffff"}}`), "不一致"},
	} {
		if _, err := tokensFromResponse(withResponse(tc.cookies...), tc.body); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want 含 %q", name, err, tc.want)
		}
	}
}

func TestToMygoCookieExpiry(t *testing.T) {
	c := toMygoCookie(&http.Cookie{Name: "a", Value: "1", MaxAge: -1}, "example.com")
	if !c.Expires.Equal(time.Unix(0, 0)) {
		t.Fatalf("Max-Age=-1 应立即失效：%v", c.Expires)
	}
	c = toMygoCookie(&http.Cookie{Name: "a", Value: "1", SameSite: http.SameSiteNoneMode, Secure: true}, "example.com")
	if c.SameSite != mygo.CookieSameSiteNone || !c.Secure || !c.Expires.IsZero() {
		t.Fatalf("cookie = %+v", c)
	}
}

func TestTokenUID(t *testing.T) {
	if uid, err := tokenUID(jwt(t, map[string]any{"sub": testUID})); err != nil || uid != testUID {
		t.Fatalf("tokenUID(sub) = %q, %v", uid, err)
	}
	for _, bad := range []string{"", "x.y", "a.b.c", jwt(t, map[string]any{"uid": "admin"})} {
		if _, err := tokenUID(bad); err == nil {
			t.Fatalf("tokenUID(%q) 必须报错", bad)
		}
	}
}

func TestPlatform(t *testing.T) {
	for raw, want := range map[string]string{
		"ivec-ai.com":            "https://ivec-ai.com",
		"http://localhost:4002/": "http://localhost:4002",
		" https://ivec-ai.com ":  "https://ivec-ai.com",
		"http://h/rses/aiv":      "http://h/rses/aiv",
	} {
		setHost(t, raw)
		got, err := platform()
		if err != nil || got != want {
			t.Fatalf("platform(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, bad := range []string{"", "ftp://h", "http://", "http://u:p@h"} {
		setHost(t, bad)
		if _, err := platform(); err == nil {
			t.Fatalf("platform(%q) 必须报错", bad)
		}
	}
}

func TestAuthRequest(t *testing.T) {
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(r.Context())
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/nested":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"被拒绝","code":40301}}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"凭据错误","code":40104}`))
		}
	}))
	defer srv.Close()
	setHost(t, srv.URL)
	a := &authClient{web: func() *mygo.Session { return nil }}

	body, err := a.post(t.Context(), "/ok", map[string]any{"x": 1}, "tok", "vb_refresh=r")
	if err != nil || string(body) != `{"ok":true}` {
		t.Fatalf("post = %q, %v", body, err)
	}
	if got.Header.Get("Origin") != srv.URL || got.Header.Get("Accept") != "application/json" ||
		got.Header.Get("Content-Type") != "application/json" || got.Header.Get("Authorization") != "Bearer tok" ||
		got.Header.Get("Cookie") != "vb_refresh=r" || !strings.HasPrefix(got.Header.Get("User-Agent"), "aic-pod-desktop (") {
		t.Fatalf("请求头不对：%+v", got.Header)
	}

	_, err = a.post(t.Context(), "/deny", nil, "", "")
	var ae *authError
	if !asAuthError(err, &ae) || ae.Status != 401 || ae.Code != 40104 || ae.Message != "凭据错误" {
		t.Fatalf("401 映射 = %+v (%v)", ae, err)
	}
	_, err = a.post(t.Context(), "/nested", nil, "", "")
	if !asAuthError(err, &ae) || ae.Status != 403 || ae.Code != 40301 || ae.Message != "被拒绝" {
		t.Fatalf("嵌套错误映射 = %+v (%v)", ae, err)
	}
}

func asAuthError(err error, target **authError) bool {
	e, ok := err.(*authError)
	if ok {
		*target = e
	}
	return ok
}

// fakeOpaque 是 OPAQUE WASM 的假实现：按方法名回固定消息，并记下调用。
type fakeOpaque struct {
	calls    [][]any
	releases int
}

func (f *fakeOpaque) call(method string, args ...any) (json.RawMessage, error) {
	f.calls = append(f.calls, append([]any{method}, args...))
	switch method {
	case "loginInit":
		return json.RawMessage(`{"id":"l1","message":"ke1"}`), nil
	case "loginFinish":
		return json.RawMessage(`{"message":"ke3"}`), nil
	case "registrationInit":
		return json.RawMessage(`{"id":"r1","message":"req"}`), nil
	case "registrationFinalize":
		return json.RawMessage(`{"message":"rec"}`), nil
	}
	return nil, fmt.Errorf("unexpected OPAQUE call %s", method)
}

// release 记一次释放：密码仪式结束即释放桥窗口（WASM 运行时占 160+ MB）。
func (f *fakeOpaque) release() { f.releases++ }

type recorded struct {
	Path string
	Body map[string]any
}

// newAuthServer 起一个假平台：记录请求，登录 / 注册收尾回 HttpOnly 会话 cookie。
// web 会话为 nil，所以凭证解析通过后 apply 会报「会话未就绪」——测试只关心请求形状。
func newAuthServer(t *testing.T) (*authClient, *fakeOpaque, *[]recorded) {
	t.Helper()
	t.Setenv(cfg.StateDirEnv, t.TempDir())
	var log []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		log = append(log, recorded{Path: r.URL.Path, Body: body})
		switch r.URL.Path {
		case "/vb/api/auth/password/login/begin", "/vb/api/auth/password/register/begin":
			_, _ = w.Write([]byte(`{"ceremony_id":"c1","message":"server-message"}`))
		case "/vb/api/auth/password/login/finish", "/vb/api/auth/password/register/finish", "/vb/api/auth/login/code":
			http.SetCookie(w, &http.Cookie{Name: "vb_access", Value: accessJWT(t, testUID), Path: "/", HttpOnly: true})
			http.SetCookie(w, &http.Cookie{Name: "vb_refresh", Value: refreshJWT(t, testUID), Path: "/", HttpOnly: true})
			_, _ = w.Write([]byte(`{"user":{"id":"` + testUID + `"}}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	setHost(t, srv.URL)
	opaque := &fakeOpaque{}
	return &authClient{web: func() *mygo.Session { return nil }, opaque: opaque}, opaque, &log
}

func wantSessionError(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "会话未就绪") {
		t.Fatalf("err = %v, want 走到写会话一步", err)
	}
}

func TestLoginPassword(t *testing.T) {
	a, opaque, log := newAuthServer(t)
	wantSessionError(t, a.loginPassword(t.Context(), "alice", "secret"))
	if want := [][]any{{"loginInit", "secret"}, {"loginFinish", "l1", "server-message"}}; !reflect.DeepEqual(opaque.calls, want) {
		t.Fatalf("OPAQUE 调用 = %v", opaque.calls)
	}
	if opaque.releases != 1 {
		t.Fatalf("桥释放次数 = %d，want 1（仪式结束即释放）", opaque.releases)
	}
	if len(*log) != 2 || (*log)[0].Path != "/vb/api/auth/password/login/begin" || (*log)[1].Path != "/vb/api/auth/password/login/finish" {
		t.Fatalf("请求 = %+v", *log)
	}
	if (*log)[0].Body["username"] != "alice" || (*log)[0].Body["message"] != "ke1" || (*log)[0].Body["client_type"] != "app" {
		t.Fatalf("begin = %+v", (*log)[0].Body)
	}
	if (*log)[1].Body["ceremony_id"] != "c1" || (*log)[1].Body["message"] != "ke3" {
		t.Fatalf("finish = %+v", (*log)[1].Body)
	}
}

func TestRegister(t *testing.T) {
	a, opaque, log := newAuthServer(t)
	wantSessionError(t, a.register(t.Context(), registration{
		Username: "alice", Password: "secret", Phone: "13800000000", PhoneCode: "123456",
	}))
	if want := [][]any{{"registrationInit", "secret"}, {"registrationFinalize", "r1", "server-message"}}; !reflect.DeepEqual(opaque.calls, want) {
		t.Fatalf("OPAQUE 调用 = %v", opaque.calls)
	}
	if opaque.releases != 1 {
		t.Fatalf("桥释放次数 = %d，want 1（仪式结束即释放）", opaque.releases)
	}
	if len(*log) != 2 || (*log)[0].Path != "/vb/api/auth/password/register/begin" || (*log)[1].Path != "/vb/api/auth/password/register/finish" {
		t.Fatalf("请求 = %+v", *log)
	}
	begin := (*log)[0].Body
	for key, want := range map[string]any{
		"username": "alice", "message": "req", "phone": "13800000000", "phone_code": "123456", "client_type": "app",
	} {
		if begin[key] != want {
			t.Fatalf("begin[%s] = %v, want %v", key, begin[key], want)
		}
	}
	if _, ok := begin["password"]; ok {
		t.Fatal("注册请求不能带 password")
	}
	if _, ok := begin["email"]; ok {
		t.Fatal("没填邮箱就不该带 email")
	}
	if (*log)[1].Body["ceremony_id"] != "c1" || (*log)[1].Body["message"] != "rec" {
		t.Fatalf("finish = %+v", (*log)[1].Body)
	}
}

func TestLoginCodeAndSendCode(t *testing.T) {
	a, _, log := newAuthServer(t)
	wantSessionError(t, a.loginCode(t.Context(), "sms", "13800000000", "123456"))
	if len(*log) != 1 || (*log)[0].Path != "/vb/api/auth/login/code" {
		t.Fatalf("请求 = %+v", *log)
	}
	body := (*log)[0].Body
	if body["type"] != "sms" || body["target"] != "13800000000" || body["code"] != "123456" || body["client_type"] != "app" {
		t.Fatalf("login/code = %+v", body)
	}
	if err := a.sendCode(t.Context(), "email", "a@example.com", "register"); err != nil {
		t.Fatal(err)
	}
	if len(*log) != 2 || (*log)[1].Path != "/vb/api/verification/send" ||
		(*log)[1].Body["type"] != "email" || (*log)[1].Body["target"] != "a@example.com" || (*log)[1].Body["purpose"] != "register" {
		t.Fatalf("send = %+v", *log)
	}
}

func TestFetchConfig(t *testing.T) {
	t.Setenv(cfg.StateDirEnv, t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"values":{"vb":{
			"auth.login.methods":["password","phone_code","email_code"],
			"auth.registration.enabled":true,
			"auth.registration.require_phone":true,
			"email.enabled":false,
			"sms.enabled":true,
			"auth.legal.terms_url":"/legal/terms.html",
			"auth.legal.privacy_url":"https://cdn.example.com/privacy.html"
		}}}`))
	}))
	defer srv.Close()
	setHost(t, srv.URL)
	a := &authClient{web: func() *mygo.Session { return nil }}
	ac, docs, err := a.fetchConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := (authConfig{PasswordLogin: true, SmsCode: true, Registration: true, RequirePhone: true}); ac != want {
		t.Fatalf("config = %+v, want %+v", ac, want)
	}
	if len(docs) != 2 || docs[0].Kind != "terms" || docs[0].URL != srv.URL+"/legal/terms.html" ||
		docs[1].Kind != "privacy" || docs[1].URL != "https://cdn.example.com/privacy.html" {
		t.Fatalf("docs = %+v", docs)
	}
}

// refresh cookie 的 Path 只覆盖刷新接口：按站点根 URL 过滤会漏掉它，误判成未登录。
func TestPickSession(t *testing.T) {
	access, refresh, ok := pickSession([]mygo.Cookie{
		{Name: "vb_access", Value: "a", Domain: "localhost", Path: "/"},
		{Name: "vb_refresh", Value: "r", Domain: "localhost", Path: "/vb/api/auth/refresh"},
		{Name: "vb_access", Value: "other", Domain: "ivec-ai.com", Path: "/"},
		{Name: "vb_refresh", Value: "other", Domain: ".ivec-ai.com", Path: "/"},
	}, "localhost")
	if !ok || access.Value != "a" || refresh.Value != "r" {
		t.Fatalf("pickSession = %q %q %v", access.Value, refresh.Value, ok)
	}
	if _, _, ok := pickSession([]mygo.Cookie{
		{Name: "vb_access", Value: "a", Domain: "ivec-ai.com"},
		{Name: "vb_refresh", Value: "r", Domain: "ivec-ai.com"},
	}, "localhost"); ok {
		t.Fatal("别的平台的 cookie 不算登录态")
	}
	if _, _, ok := pickSession([]mygo.Cookie{{Name: "vb_access", Value: "a", Domain: "localhost"}}, "localhost"); ok {
		t.Fatal("缺 refresh 不算登录态")
	}
}

func TestAuthText(t *testing.T) {
	texts := map[string]string{"error.40104": "用户名或密码错误", "native.network_error": "连不上"}
	tr := func(key string) string {
		if v, ok := texts[key]; ok {
			return v
		}
		return key
	}
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"业务码有文案": {&authError{Code: 40104, Message: "bad credentials"}, "用户名或密码错误"},
		"业务码无文案": {&authError{Code: 40999, Message: "raw"}, "raw"},
		"网络不通":   {&authError{Network: true, Message: "dial tcp"}, "连不上"},
		"普通错误":   {errors.New("plain"), "plain"},
	} {
		if got := authText(tc.err, tr); got != tc.want {
			t.Fatalf("%s: authText = %q, want %q", name, got, tc.want)
		}
	}
}
