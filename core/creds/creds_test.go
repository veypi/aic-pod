package creds

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	t.Setenv("USERPROFILE", home) // windows 上 os.UserHomeDir 取 USERPROFILE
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

func TestBindWaitsForConfigUpdate(t *testing.T) {
	isolate(t)
	_, key := newCredential("0006")
	unlock := cfg.LockUpdate()
	done := make(chan error, 1)
	go func() { done <- Bind(key) }()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("Bind completed while another config transaction held the lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Bind did not finish after releasing the config lock")
	}
	if got := readSavedKey(t); got != key {
		t.Fatalf("saved key = %q", got)
	}
}

func TestDeriveNewCredential(t *testing.T) {
	isolate(t)
	hostID, key := newCredential("0007")
	var uuids []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token-1" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["client_type"] != "app" || body["device_uuid"] == "" {
			t.Errorf("body = %+v", body)
		}
		if len(uuids) == 0 && body["credential"] != "" {
			t.Errorf("首次派生不该出示本地凭证：%+v", body)
		}
		uuids = append(uuids, body["device_uuid"])
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID, "credential": key})
	}))
	defer srv.Close()

	res, err := Derive(context.Background(), srv.URL, "token-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.HostID != hostID || res.Reused {
		t.Fatalf("res = %+v", res)
	}
	if got := readSavedKey(t); got != key {
		t.Fatalf("config.yaml key = %q, want 新签发的凭证", got)
	}
	if Current() != key {
		t.Fatalf("Current() = %q, want 同进程立刻看到新凭证", Current())
	}
	// 设备身份落盘一次后复用（同一接入点重复派生复用同一行设备）。
	if _, err := Derive(context.Background(), srv.URL, "token-1"); err != nil {
		t.Fatal(err)
	}
	if len(uuids) != 2 || uuids[0] != uuids[1] {
		t.Fatalf("device_uuid 必须复用：%v", uuids)
	}
	dir, _ := cfg.StateDir()
	if b, err := os.ReadFile(filepath.Join(dir, "device-uuid")); err != nil || strings.TrimSpace(string(b)) != uuids[0] {
		t.Fatalf("device-uuid 未落盘：%q %v", b, err)
	}
}

func TestDeriveReusedKeepsLocal(t *testing.T) {
	isolate(t)
	hostID, key := newCredential("0003")
	if err := Bind(key); err != nil {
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
			t.Errorf("Derive 只能出示前三段 JWT，secret 不得上 wire：%q", body["credential"])
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID, "reused": true})
	}))
	defer srv.Close()
	res, err := Derive(context.Background(), srv.URL, "t")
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

func TestDeriveRejectsMismatch(t *testing.T) {
	isolate(t)
	_, key := newCredential("0003")
	if err := Bind(key); err != nil {
		t.Fatal(err)
	}
	otherHost, _ := newCredential("0009")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": otherHost, "uid": testUID, "reused": true})
	}))
	defer srv.Close()
	if _, err := Derive(context.Background(), srv.URL, "t"); err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("Derive() = %v, want 归属不一致", err)
	}
}

func TestDeriveRejectsMalformedNewCredential(t *testing.T) {
	isolate(t)
	hostID, _ := newCredential("0005")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID, "credential": "garbage"})
	}))
	defer srv.Close()
	if _, err := Derive(context.Background(), srv.URL, "t"); err == nil {
		t.Fatal("非法凭证必须报错")
	}
	if got := readSavedKey(t); got != "" {
		t.Fatalf("非法凭证不该写盘，got %q", got)
	}
}

func TestDeriveRequiresAccessToken(t *testing.T) {
	isolate(t)
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer srv.Close()
	if _, err := Derive(context.Background(), srv.URL, ""); err == nil {
		t.Fatal("缺 access token 必须报错")
	}
	if called {
		t.Fatal("缺 access token 不该发请求")
	}
}

func TestDeriveHTTPError(t *testing.T) {
	isolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	if _, err := Derive(context.Background(), srv.URL, "t"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("Derive() = %v, want 401", err)
	}
}

func TestBindAndClear(t *testing.T) {
	isolate(t)
	if err := Bind("garbage"); err == nil {
		t.Fatal("非法凭证必须拒绝")
	}
	if Current() != "" || readSavedKey(t) != "" {
		t.Fatal("非法凭证不该写盘")
	}
	_, key := newCredential("0001")
	if err := Bind(key); err != nil {
		t.Fatal(err)
	}
	if Current() != key || readSavedKey(t) != key {
		t.Fatalf("Bind 后 Current=%q saved=%q", Current(), readSavedKey(t))
	}
	if err := Clear(); err != nil {
		t.Fatal(err)
	}
	if Current() != "" || readSavedKey(t) != "" {
		t.Fatalf("Clear 后 Current=%q saved=%q", Current(), readSavedKey(t))
	}
}
