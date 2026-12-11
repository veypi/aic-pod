package creds

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/protocol"
)

const testUID = "0123456789abcdef0123456789abcdef"

// newCredential 构造合法设备凭证（uid 前缀 = host_id 前 32 位）。
func newCredential(seq string) (hostID, key string) {
	hostID = testUID + seq
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"uid":%q,"ver":1,"type":"static"}`, testUID)))
	return hostID, hostID + ".e30." + payload + ".sig.secret"
}

func isolate(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	old := cfg.Global.Key
	t.Cleanup(func() { cfg.Global.Key = old })
}

func readSavedKey(t *testing.T) string {
	t.Helper()
	o, err := cfg.LoadFile()
	if err != nil {
		t.Fatal(err)
	}
	return o.Key
}

func TestEnsureNewCredential(t *testing.T) {
	isolate(t)
	hostID, key := newCredential("0007")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token-1" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["credential"] != "" || body["client_id"] != "c1" || body["device_uuid"] != "d1" {
			t.Errorf("body = %+v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID, "credential": key})
	}))
	defer srv.Close()

	res, err := Ensure(context.Background(), srv.URL, EnsureRequest{
		AccessToken: "token-1", DeviceUUID: "d1", ClientID: "c1", ClientType: "cli",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.HostID != hostID || res.Reused {
		t.Fatalf("res = %+v", res)
	}
	if got := readSavedKey(t); got != key {
		t.Fatalf("config.yaml key = %q, want 新签发的凭证", got)
	}
}

func TestEnsureReusedKeepsLocal(t *testing.T) {
	isolate(t)
	hostID, key := newCredential("0003")
	cfg.Global.Key = key
	if err := save(key); err != nil {
		t.Fatal(err)
	}
	current, err := protocol.ParseDeviceCredential(key)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["credential"] != current.AuthToken || strings.Contains(body["credential"], current.Secret) {
			t.Errorf("Ensure 只能出示前三段 JWT，secret 不得上 wire：%q", body["credential"])
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID, "reused": true})
	}))
	defer srv.Close()
	res, err := Ensure(context.Background(), srv.URL, EnsureRequest{AccessToken: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Reused || res.HostID != hostID {
		t.Fatalf("res = %+v", res)
	}
	if got := readSavedKey(t); got != key {
		t.Fatal("复用不该改动本地凭证")
	}
}

func TestEnsureRejectsMismatch(t *testing.T) {
	isolate(t)
	_, key := newCredential("0003")
	cfg.Global.Key = key
	otherHost, _ := newCredential("0009")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": otherHost, "uid": testUID, "reused": true})
	}))
	defer srv.Close()
	if _, err := Ensure(context.Background(), srv.URL, EnsureRequest{AccessToken: "t"}); err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("Ensure() = %v, want 归属不一致", err)
	}
}

func TestEnsureRejectsMalformedNewCredential(t *testing.T) {
	isolate(t)
	hostID, _ := newCredential("0005")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID, "credential": "garbage"})
	}))
	defer srv.Close()
	if _, err := Ensure(context.Background(), srv.URL, EnsureRequest{AccessToken: "t"}); err == nil {
		t.Fatal("非法凭证必须报错")
	}
	if got := readSavedKey(t); got != "" {
		t.Fatalf("非法凭证不该写盘，got %q", got)
	}
}

func TestEnsureRequiresAccessToken(t *testing.T) {
	isolate(t)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer srv.Close()
	if _, err := Ensure(context.Background(), srv.URL, EnsureRequest{}); err == nil {
		t.Fatal("缺 access token 必须报错")
	}
	if called {
		t.Fatal("缺 access token 不该发请求")
	}
}

func TestEnsureHTTPError(t *testing.T) {
	isolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	if _, err := Ensure(context.Background(), srv.URL, EnsureRequest{AccessToken: "t"}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("Ensure() = %v, want 401", err)
	}
}
