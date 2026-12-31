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
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/veypi/aic-pod/core/cfg"
)

const testUID = "0123456789abcdef0123456789abcdef"

// newCredential 构造合法设备凭证（uid 前缀 = host_id 前 32 位）。
func newCredential(seq string) (hostID, key string) {
	return newCredentialWithLifetime(seq, 1, time.Duration(DefaultIssueTTLSeconds)*time.Second)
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

func TestEnsureIssuesOnceThenReusesLocal(t *testing.T) {
	isolate(t)
	hostID, key := newCredential("0007")
	var uuids []string
	issueCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token-1" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/link/ensure":
			for _, forbidden := range []string{"credential", "client_id", "client_name", "client_type", "client_os", "lifetime_seconds"} {
				if _, ok := body[forbidden]; ok {
					t.Errorf("ensure 不应包含旧字段 %s: %+v", forbidden, body)
				}
			}
			if body["type"] != "app" || body["os"] != runtime.GOOS || body["name"] == "" || body["device_uuid"] == "" {
				t.Errorf("ensure body = %+v", body)
			}
			if v, ok := body["parent_host_id"]; !ok || v != "" {
				t.Errorf("顶级 ensure parent_host_id 应为空串: %+v", body)
			}
			uuids = append(uuids, body["device_uuid"].(string))
			_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "host_ref": "0007", "uid": testUID})
		case "/api/link/issue":
			issueCalls++
			if body["host_id"] != hostID || body["ttl_seconds"] != float64(DefaultIssueTTLSeconds) || DefaultIssueTTLSeconds != 315360000 {
				t.Errorf("issue body = %+v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"host_id": hostID, "host_ref": "0007", "uid": testUID,
				"key_id": "key-1", "version": 1, "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				"credential": key,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := Ensure(context.Background(), srv.URL, "token-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.HostID != hostID || res.Reused || issueCalls != 1 {
		t.Fatalf("res = %+v issueCalls=%d", res, issueCalls)
	}
	if got := readSavedKey(t); got != key || Current() != key {
		t.Fatalf("saved/current key = %q/%q, want %q", got, Current(), key)
	}

	// 日常已有本地 Credential 再启动：仍 Ensure，但绝不重复 Issue。
	res2, err := Ensure(context.Background(), srv.URL, "token-1")
	if err != nil || !res2.Reused || issueCalls != 1 {
		t.Fatalf("第二次 Ensure: res=%+v err=%v issueCalls=%d", res2, err, issueCalls)
	}
	if len(uuids) != 2 || uuids[0] != uuids[1] {
		t.Fatalf("device_uuid 必须复用：%v", uuids)
	}
	dir, _ := cfg.StateDir()
	if b, err := os.ReadFile(filepath.Join(dir, "device-uuid")); err != nil || strings.TrimSpace(string(b)) != uuids[0] {
		t.Fatalf("device-uuid 未落盘：%q %v", b, err)
	}
}

func TestRefreshForcesIssueEvenWithLocalCredential(t *testing.T) {
	isolate(t)
	hostID, key := newCredentialWithLifetime("0003", 1, time.Hour)
	_, renewedKey := newCredentialWithLifetime("0003", 4, time.Hour)
	_ = Bind(key)
	issueCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/link/issue" {
			issueCalls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["ttl_seconds"] != float64(3600) {
				t.Errorf("Refresh must preserve the original TTL: %+v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID, "credential": renewedKey})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID})
	}))
	defer srv.Close()
	res, err := Refresh(context.Background(), srv.URL, "t")
	if err != nil || res.Reused || issueCalls != 1 || Current() != renewedKey {
		t.Fatalf("Refresh: res=%+v err=%v issueCalls=%d", res, err, issueCalls)
	}
}

func newCredentialWithVer(seq string, ver int) (string, string) {
	return newCredentialWithLifetime(seq, ver, time.Duration(DefaultIssueTTLSeconds)*time.Second)
}

func newCredentialWithLifetime(seq string, ver int, lifetime time.Duration) (string, string) {
	hostID := testUID + seq
	now := time.Now()
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(
		`{"uid":%q,"ver":%d,"type":"static","iat":%d,"exp":%d}`,
		testUID, ver, now.Unix(), now.Add(lifetime).Unix(),
	)))
	return hostID, hostID + ".e30." + payload + ".sig.secret"
}

func TestEnsureReusesPreexistingLocalWithoutIssue(t *testing.T) {
	isolate(t)
	hostID, key := newCredential("0003")
	if err := Bind(key); err != nil {
		t.Fatal(err)
	}
	issueCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/link/issue" {
			issueCalls++
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "host_ref": "0003", "uid": testUID})
	}))
	defer srv.Close()
	res, err := Ensure(context.Background(), srv.URL, "t")
	if err != nil || !res.Reused || issueCalls != 0 || Current() != key {
		t.Fatalf("res=%+v err=%v issueCalls=%d", res, err, issueCalls)
	}
}

func TestEnsureIssuesWhenLocalCredentialBelongsToAnotherHost(t *testing.T) {
	isolate(t)
	_, oldKey := newCredential("0003")
	newHost, newKey := newCredential("0008")
	_ = Bind(oldKey)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/link/issue" {
			_ = json.NewEncoder(w).Encode(map[string]any{"host_id": newHost, "uid": testUID, "credential": newKey})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": newHost, "uid": testUID})
	}))
	defer srv.Close()
	res, err := Ensure(context.Background(), srv.URL, "t")
	if err != nil || res.Reused || res.HostID != newHost || Current() != newKey {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestEnsureRejectsMismatchedIssueCredential(t *testing.T) {
	isolate(t)
	hostID, _ := newCredential("0005")
	otherHost, otherKey := newCredential("0009")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/link/issue" {
			_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID, "credential": otherKey})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": otherHost, "uid": testUID})
	}))
	defer srv.Close()
	if _, err := Ensure(context.Background(), srv.URL, "t"); err == nil {
		t.Fatal("凭证与 ensure host 不一致必须报错")
	}
	if Current() != "" {
		t.Fatal("错误凭证不该写盘")
	}
}

func TestEnsureRejectsMalformedNewCredential(t *testing.T) {
	isolate(t)
	hostID, _ := newCredential("0005")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/link/issue" {
			_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID, "credential": "garbage"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID})
	}))
	defer srv.Close()
	if _, err := Ensure(context.Background(), srv.URL, "t"); err == nil {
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
	if _, err := Ensure(context.Background(), srv.URL, ""); err == nil {
		t.Fatal("缺 access token 必须报错")
	}
	if called {
		t.Fatal("缺 access token 不该发请求")
	}
}

func TestEnsureHTTPError(t *testing.T) {
	isolate(t)
	hostID, _ := newCredential("0005")
	for _, failPath := range []string{"/api/link/ensure", "/api/link/issue"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == failPath {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"host_id": hostID, "uid": testUID})
		}))
		_, err := Ensure(context.Background(), srv.URL, "t")
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), "401") {
			t.Fatalf("Ensure(%s) = %v, want 401", failPath, err)
		}
	}
	if Current() != "" {
		t.Fatal("失败路径不得写入凭证")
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
