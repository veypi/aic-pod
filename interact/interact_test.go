package interact

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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

	tea "charm.land/bubbletea/v2"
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

// fakePlatform 是 httptest 假平台，SSE 帧形状与 aic 真实 SessionEvent 一致。
type fakePlatform struct {
	*httptest.Server
	mu         sync.Mutex
	bodies     []SubmitRequest
	rawBodies  []map[string]any
	lastBearer string
	stopped    []string
	onSubmit   func(w http.ResponseWriter, r *http.Request, body SubmitRequest, idx int)
	stopCh     chan string
}

func newFakePlatform(t *testing.T) *fakePlatform {
	t.Helper()
	f := &fakePlatform{stopCh: make(chan string, 16)}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.lastBearer = r.Header.Get("Authorization")
		f.mu.Unlock()
		switch {
		case r.URL.Path == agentsPath && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
				{"id": "a1", "name": "测试 Agent", "status": "active", "model": "model-a"},
				{"id": "a2", "name": "代码 Agent", "status": "active", "model": "model-b"},
			}})
		case r.URL.Path == sessionsPath && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
				{"id": "s-old-1", "title": "第一个历史会话"},
				{"id": "s-old-2", "title": "第二个历史会话"},
			}})
		case r.URL.Path == sessionsPath && r.Method == http.MethodPost:
			raw, _ := io.ReadAll(r.Body)
			var body SubmitRequest
			_ = json.Unmarshal(raw, &body)
			var rawMap map[string]any
			_ = json.Unmarshal(raw, &rawMap)
			f.mu.Lock()
			idx := len(f.bodies)
			f.bodies = append(f.bodies, body)
			f.rawBodies = append(f.rawBodies, rawMap)
			f.mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if f.onSubmit != nil {
				f.onSubmit(w, r, body, idx)
				return
			}
			sseWrite(w, "session.accepted", `{"type":"session.accepted","accepted":{"session_id":"s1","model":"model-a"}}`)
			sseWrite(w, "MESSAGE_DELTA", `{"type":"MESSAGE_DELTA","message_id":"m1","kind":"text","delta":"你好"}`)
			sseWrite(w, "MESSAGE_DELTA", `{"type":"MESSAGE_DELTA","message_id":"m1","kind":"text","delta":"、世界"}`)
			sseWrite(w, "SESSION_STATE", `{"type":"SESSION_STATE","session":{"status":"idle","total_tokens":42}}`)
			sseWrite(w, "session.done", `{"type":"session.done","session_id":"s1","rev":3}`)
		case strings.HasSuffix(r.URL.Path, "/stop") && r.Method == http.MethodPost:
			f.mu.Lock()
			f.stopped = append(f.stopped, r.URL.Path)
			f.mu.Unlock()
			select {
			case f.stopCh <- r.URL.Path:
			default:
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.Server.Close)
	return f
}

func sseWrite(w http.ResponseWriter, event, data string) {
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}

func isolateStateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AIC_STATE_DIR", dir)
	t.Setenv("HOME", dir)
	return dir
}

func testClientFor(t *testing.T, f *fakePlatform) *Client {
	t.Helper()
	_, key, _ := testCredential()
	c, err := NewClient(f.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTUIPipeRound(t *testing.T) {
	isolateStateDir(t)
	f := newFakePlatform(t)
	c := testClientFor(t, f)
	var out strings.Builder
	err := Run(context.Background(), c, Options{
		Stdin: strings.NewReader("你好\n"), Stdout: &out, Stderr: io.Discard, Signals: make(chan os.Signal),
	})
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "测试 Agent") || !strings.Contains(got, "你好、世界") {
		t.Fatalf("输出缺少 banner 或流式正文：\n%s", got)
	}
	if strings.Contains(got, "\x1b[") {
		t.Fatalf("非 TTY 输出不应包含 ANSI 控制序列：%q", got)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies) != 1 {
		t.Fatalf("提交次数 = %d, want 1", len(f.bodies))
	}
	b := f.bodies[0]
	if b.AgentID != "a1" || len(b.Input) != 1 || b.Input[0].Text != "你好" {
		t.Fatalf("提交体 = %+v", b)
	}
	if f.rawBodies[0]["stream"] != true {
		t.Fatalf("stream 字段 = %v, want true", f.rawBodies[0]["stream"])
	}
	_, _, bearer := testCredential()
	if f.lastBearer != "Bearer "+bearer {
		t.Fatalf("Authorization = %q", f.lastBearer)
	}

	p, err := selectionPath()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读取 agent.json: %v", err)
	}
	var sel Selection
	if err := json.Unmarshal(data, &sel); err != nil {
		t.Fatal(err)
	}
	if sel.AgentID != "a1" || sel.SessionID != "s1" {
		t.Fatalf("记忆 = %+v, want a1/s1", sel)
	}
	if filepath.Base(p) != "agent.json" {
		t.Fatalf("记忆路径异常: %s", p)
	}
}

func TestTUIPipeSlashListsModelAndNestedSessionError(t *testing.T) {
	isolateStateDir(t)
	f := newFakePlatform(t)
	f.onSubmit = func(w http.ResponseWriter, r *http.Request, body SubmitRequest, idx int) {
		sseWrite(w, "session.accepted", `{"type":"session.accepted","accepted":{"session_id":"s-err","model":"m-override"}}`)
		sseWrite(w, "SESSION_STATE", `{"type":"SESSION_STATE","session":{"status":"error","last_error":"上游额度不足"}}`)
		sseWrite(w, "session.done", `{"type":"session.done","session_id":"s-err","rev":2}`)
	}
	input := "/agents\n/model m-override\n触发错误\n"
	var out strings.Builder
	err := Run(context.Background(), testClientFor(t, f), Options{
		Stdin: strings.NewReader(input), Stdout: &out, Stderr: io.Discard, Signals: make(chan os.Signal),
	})
	if err != nil {
		t.Fatalf("Run() = %v", err)
	}
	got := out.String()
	for _, want := range []string{"代码 Agent (a2)", "模型已设为 m-override", "上游额度不足"} {
		if !strings.Contains(got, want) {
			t.Fatalf("输出缺少 %q：\n%s", want, got)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies) != 1 || f.bodies[0].Model != "m-override" || f.bodies[0].Input[0].Text != "触发错误" {
		t.Fatalf("提交体 = %+v", f.bodies)
	}
}

// notifyOnceWriter 在输出中首次出现指定子串时关闭通知 channel（并发写由外层 syncWriter 串行化）。
type notifyOnceWriter struct {
	w    io.Writer
	sub  string
	once sync.Once
	ch   chan struct{}
}

func (n *notifyOnceWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), n.sub) {
		n.once.Do(func() { close(n.ch) })
	}
	return n.w.Write(p)
}

func TestTUIPipeQueueAndEOFExit(t *testing.T) {
	isolateStateDir(t)
	f := newFakePlatform(t)
	releaseFirst := make(chan struct{})
	f.onSubmit = func(w http.ResponseWriter, r *http.Request, body SubmitRequest, idx int) {
		sseWrite(w, "session.accepted", `{"type":"session.accepted","accepted":{"session_id":"s-q"}}`)
		if idx == 0 {
			select {
			case <-releaseFirst:
			case <-r.Context().Done():
				return
			}
			sseWrite(w, "MESSAGE_DELTA", `{"type":"MESSAGE_DELTA","message_id":"m1","kind":"text","delta":"答一"}`)
		} else {
			sseWrite(w, "MESSAGE_DELTA", `{"type":"MESSAGE_DELTA","message_id":"m2","kind":"text","delta":"答二"}`)
		}
		sseWrite(w, "session.done", `{"type":"session.done","session_id":"s-q","rev":3}`)
	}

	queuedCh := make(chan struct{})
	var rawOut strings.Builder
	nw := &notifyOnceWriter{w: &rawOut, sub: "已排队（第 1 条", ch: queuedCh}
	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(context.Background(), testClientFor(t, f), Options{
			Stdin: strings.NewReader("问题一\n问题二\n"), Stdout: nw, Stderr: io.Discard, Signals: make(chan os.Signal),
		})
	}()

	select {
	case <-queuedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("第二条输入未进入排队")
	}
	close(releaseFirst)
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run() = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("EOF 且队列清空后未自动退出")
	}

	got := rawOut.String()
	i1, i2 := strings.Index(got, "答一"), strings.Index(got, "答二")
	if i1 < 0 || i2 < 0 || i2 < i1 {
		t.Fatalf("两轮输出顺序异常（i1=%d i2=%d）：\n%s", i1, i2, got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies) != 2 || f.bodies[0].Input[0].Text != "问题一" || f.bodies[1].Input[0].Text != "问题二" {
		t.Fatalf("提交顺序不符：%+v", f.bodies)
	}
}

// syncBuffer 供 Bubble Tea 实时渲染器并发写；可在出现指定文本时关闭 ready channel。
type syncBuffer struct {
	mu    sync.Mutex
	b     bytes.Buffer
	sub   string
	once  sync.Once
	ready chan struct{}
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	n, err := s.b.Write(p)
	matched := s.sub != "" && strings.Contains(s.b.String(), s.sub)
	s.mu.Unlock()
	if matched {
		s.once.Do(func() { close(s.ready) })
	}
	return n, err
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestTUILiveInlineMultilinePasteStream(t *testing.T) {
	isolateStateDir(t)
	f := newFakePlatform(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	agents := []Agent{{ID: "a1", Name: "测试 Agent", Model: "model-a"}}
	m := newTUIModel(modelInit{
		ctx: ctx, client: testClientFor(t, f), agents: agents,
		agentID: "a1", agentName: "测试 Agent", plain: false, out: io.Discard,
	})

	sbuf := &syncBuffer{sub: "你好、世界", ready: make(chan struct{})}
	p := tea.NewProgram(m,
		tea.WithContext(ctx),
		tea.WithInput(nil),
		tea.WithOutput(sbuf),
		tea.WithWindowSize(90, 28),
		tea.WithoutSignalHandler(),
	)
	runErr := make(chan error, 1)
	go func() {
		_, err := p.Run()
		runErr <- err
	}()

	// bracketed paste 多行内容进输入框，不触发自动发送；随后 Enter 一次性提交。
	p.Send(tea.PasteMsg{Content: "多行第一行\n多行第二行"})
	p.Send(tea.KeyPressMsg{Code: tea.KeyEnter})

	select {
	case <-sbuf.ready:
	case <-time.After(10 * time.Second):
		t.Fatal("完整助手回复未渲染到终端输出")
	}
	p.Quit()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Program.Run() = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("p.Quit() 后未退出")
	}

	f.mu.Lock()
	if len(f.bodies) != 1 || f.bodies[0].Input[0].Text != "多行第一行\n多行第二行" {
		f.mu.Unlock()
		t.Fatalf("多行粘贴提交体不符：%+v", f.bodies)
	}
	f.mu.Unlock()

	screen := sbuf.String()
	if !strings.Contains(screen, "多行第一行") || !strings.Contains(screen, "你好") {
		t.Fatalf("inline 输出未包含用户块/助手块：\n%s", screen)
	}
}

func TestRunRequiresAgents(t *testing.T) {
	isolateStateDir(t)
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
	isolateStateDir(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()
	_, key, _ := testCredential()
	c, _ := NewClient(srv.URL, key)
	err := Run(context.Background(), c, Options{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard, Signals: make(chan os.Signal)})
	var apiErr *APIError
	if err == nil || !strings.Contains(err.Error(), "401") || !errors.As(err, &apiErr) {
		t.Fatalf("Run() = %v, want *APIError 401", err)
	}
}
