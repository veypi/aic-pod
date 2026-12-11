package interact

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// testCredential 构造合法设备凭证（uid 32 位 + host_id 36 位 + 四段 vbase credential）。
func testCredential() (hostID, key, bearer string) {
	uid := "0123456789abcdef0123456789abcdef"
	hostID = uid + "0001"
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"uid":%q,"ver":1,"type":"static"}`, uid)))
	bearer = "e30." + payload + ".sig"
	return hostID, hostID + "." + bearer + ".secret", bearer
}

func TestNewClientUsesDeviceJWT(t *testing.T) {
	_, key, bearer := testCredential()
	c, err := NewClient("https://ivec-ai.com/", key)
	if err != nil {
		t.Fatal(err)
	}
	if c.AuthToken != bearer {
		t.Fatalf("AuthToken = %q, want 前 3 段 JWT %q", c.AuthToken, bearer)
	}
	if c.BaseURL != "https://ivec-ai.com" {
		t.Fatalf("BaseURL = %q", c.BaseURL)
	}
	// 未绑定/非法凭证 → fail fast
	if _, err := NewClient("https://ivec-ai.com", "not-a-credential"); err == nil {
		t.Fatal("invalid credential must fail")
	}
}

func TestReadSSE(t *testing.T) {
	in := strings.Join([]string{
		": keep-alive", "",
		"event: session.accepted", `data: {"accepted":{"session_id":"s1"}}`, "",
		"event: MESSAGE_DELTA", `data: {"kind":"text","delta":"你"}`, `data: {"delta":"好"}`, "",
		": keep-alive", "",
		"event: UNKNOWN_FUTURE_EVENT", `data: {"x":1}`, "",
	}, "\n")
	events := make(chan Event, 8)
	readSSE(strings.NewReader(in), events)
	var got []Event
	for ev := range events {
		got = append(got, ev)
	}
	if len(got) != 3 {
		t.Fatalf("events = %d, want 3（心跳必须忽略）: %+v", len(got), got)
	}
	if got[0].Name != "session.accepted" {
		t.Fatalf("first = %q", got[0].Name)
	}
	// 多行 data 以 \n 拼接
	if string(got[1].Data) != "{\"kind\":\"text\",\"delta\":\"你\"}\n{\"delta\":\"好\"}" {
		t.Fatalf("multi-line data = %q", got[1].Data)
	}
	if got[2].Name != "UNKNOWN_FUTURE_EVENT" {
		t.Fatalf("unknown event must pass through: %q", got[2].Name)
	}
}

func TestAPIErrorHint(t *testing.T) {
	if h := (&APIError{Status: 401}).Hint(); !strings.Contains(h, "aic bind") {
		t.Fatalf("401 hint = %q", h)
	}
	if h := (&APIError{Status: 403}).Hint(); !strings.Contains(h, "AI 能力接口") {
		t.Fatalf("403 hint = %q", h)
	}
	if h := (&APIError{Status: 500}).Hint(); h != "" {
		t.Fatalf("500 hint = %q, want empty", h)
	}
}

// fakePlatform 是 httptest 假平台（设备凭证 + AI 能力面）。
type fakePlatform struct {
	*httptest.Server
	mu         sync.Mutex
	stopped    []string
	lastBearer string
	lastBody   SubmitRequest
	submitted  chan struct{}
	block      bool
}

func newFakePlatform(t *testing.T, block bool) *fakePlatform {
	f := &fakePlatform{submitted: make(chan struct{}), block: block}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.lastBearer = r.Header.Get("Authorization")
		f.mu.Unlock()
		switch {
		case r.URL.Path == agentsPath:
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{{"id": "a1", "name": "测试 Agent", "status": "active"}}})
		case r.URL.Path == sessionsPath && r.Method == http.MethodPost:
			var body SubmitRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.lastBody = body
			f.mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			fl := w.(http.Flusher)
			write := func(event, data string) {
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
				fl.Flush()
			}
			write("session.accepted", `{"accepted":{"session_id":"s1"}}`)
			write("MESSAGE_DELTA", `{"kind":"text","delta":"你好"}`)
			if f.block {
				select {
				case f.submitted <- struct{}{}:
				default:
				}
				<-r.Context().Done() // 保持流打开，直到客户端取消
				return
			}
			write("MESSAGE_DELTA", `{"kind":"text","delta":"，世界"}`)
			write("SESSION_STATE", `{"status":"idle"}`)
		case strings.HasSuffix(r.URL.Path, "/stop"):
			f.mu.Lock()
			f.stopped = append(f.stopped, r.URL.Path)
			f.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func runTestREPL(t *testing.T, f *fakePlatform, input string, sig <-chan os.Signal) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	_, key, _ := testCredential()
	c, err := NewClient(f.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	if sig == nil {
		sig = make(chan os.Signal)
	}
	err = Run(context.Background(), c, Options{
		Stdin: strings.NewReader(input), Stdout: &out, Stderr: &errOut, Signals: sig,
	})
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}
	return out.String(), errOut.String()
}

func TestREPLRound(t *testing.T) {
	f := newFakePlatform(t, false)
	out, errOut := runTestREPL(t, f, "你好\n", nil)
	if !strings.Contains(out, "你好，世界") {
		t.Fatalf("输出缺少流式正文：\n%s", out)
	}
	if !strings.Contains(out, "测试 Agent") {
		t.Fatalf("输出缺少 agent 名：\n%s", out)
	}
	if errOut != "" {
		t.Fatalf("stderr = %q", errOut)
	}
	// Bearer = 设备凭证前 3 段；提交体带 agent_id 与 stream
	_, _, bearer := testCredential()
	if f.lastBearer != "Bearer "+bearer {
		t.Fatalf("Authorization = %q", f.lastBearer)
	}
	if f.lastBody.AgentID != "a1" || len(f.lastBody.Input) != 1 || f.lastBody.Input[0].Text != "你好" {
		t.Fatalf("提交体 = %+v", f.lastBody)
	}
	// 记忆：session_id 来自 session.accepted
	dir, _ := os.UserHomeDir()
	b, err := os.ReadFile(filepath.Join(dir, ".aic", "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	var sel Selection
	if err := json.Unmarshal(b, &sel); err != nil {
		t.Fatal(err)
	}
	if sel.AgentID != "a1" || sel.SessionID != "s1" {
		t.Fatalf("记忆 = %+v, want a1/s1", sel)
	}
}

// notifyWriter 在 stdout 出现指定文本时通知（用于确定性地在流式中途发 Ctrl-C）。
type notifyWriter struct {
	w    io.Writer
	once sync.Once
	ch   chan struct{}
}

func (n *notifyWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "你好") {
		n.once.Do(func() { close(n.ch) })
	}
	return n.w.Write(p)
}

func TestREPLInterruptStopsSession(t *testing.T) {
	f := newFakePlatform(t, true)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	_, key, _ := testCredential()
	c, err := NewClient(f.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	sig := make(chan os.Signal, 2)
	var out, errOut strings.Builder
	nw := &notifyWriter{w: &out, ch: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), c, Options{
			Stdin: strings.NewReader("你好\n"), Stdout: nw, Stderr: &errOut, Signals: sig,
		})
	}()
	select {
	case <-nw.ch: // 正文已开始渲染 → 此时 session.accepted 已处理，sessionID=s1
	case <-time.After(10 * time.Second):
		t.Fatal("没有收到流式正文")
	}
	sig <- os.Interrupt // 运行中 Ctrl-C = /stop + 断流
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Ctrl-C 后未退出")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.stopped) != 1 || f.stopped[0] != sessionsPath+"/s1/stop" {
		t.Fatalf("stopped = %v, want /api/ai/sessions/s1/stop", f.stopped)
	}
}

func TestRunRequiresAgents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
	}))
	defer srv.Close()
	_, key, _ := testCredential()
	c, _ := NewClient(srv.URL, key)
	err := Run(context.Background(), c, Options{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard, Signals: make(chan os.Signal)})
	if err == nil || !strings.Contains(err.Error(), "没有可用 agent") {
		t.Fatalf("Run() = %v, want 没有可用 agent", err)
	}
}

func TestRunUnauthorizedHint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()
	_, key, _ := testCredential()
	c, _ := NewClient(srv.URL, key)
	err := Run(context.Background(), c, Options{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard, Signals: make(chan os.Signal)})
	var apiErr *APIError
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("Run() = %v, want 401", err)
	}
	if !strings.Contains(fmt.Sprint(err), "401") {
		t.Fatal(err)
	}
	_ = apiErr
}
