package host

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestResolveProtocolInfoURL(t *testing.T) {
	cases := map[string]string{
		"https://ivec-ai.com":       "https://ivec-ai.com/api/link/protocol",
		"wss://ivec-ai.com/prefix":  "https://ivec-ai.com/prefix/api/link/protocol",
		"http://127.0.0.1:4000/api": "http://127.0.0.1:4000/api/api/link/protocol",
		"127.0.0.1:4000":            "https://127.0.0.1:4000/api/link/protocol",
	}
	for in, want := range cases {
		if got := resolveProtocolInfoURL(in); got != want {
			t.Fatalf("resolveProtocolInfoURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFetchServerMinProtocol(t *testing.T) {
	value := "aic/1.1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/link/protocol" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"min_protocol_version": value})
	}))
	defer srv.Close()

	minVer, err := fetchServerMinProtocol(srv.URL)
	if err != nil || minVer != "aic/1.1" {
		t.Fatalf("fetchServerMinProtocol = %q, %v", minVer, err)
	}

	value = "1.1" // 裸数字不是合法版本标签，必须报错而不是误判客户端过旧
	if _, err := fetchServerMinProtocol(srv.URL); err == nil {
		t.Fatal("bare numeric min_protocol_version without aic/ prefix must be rejected")
	}
}
