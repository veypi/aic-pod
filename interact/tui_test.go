package interact

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func newUnitModel(t *testing.T, plain bool) tuiModel {
	t.Helper()
	isolateStateDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return newTUIModel(modelInit{
		ctx:       ctx,
		agents:    []Agent{{ID: "a1", Name: "测试 Agent", Model: "model-a"}, {ID: "a2", Name: "代码 Agent", Model: "model-b"}},
		agentID:   "a1",
		agentName: "测试 Agent",
		sessionID: "s-init",
		plain:     plain,
		out:       io.Discard,
	})
}

func stepModel(t *testing.T, m tuiModel, msg tea.Msg) (tuiModel, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(msg)
	tm, ok := next.(tuiModel)
	if !ok {
		t.Fatalf("model type changed: %T", next)
	}
	return tm, cmd
}

// runImmediateCmd 同步执行不嵌套 Sequence 的即时/批量命令，返回非空非 spinner 消息。
func runImmediateCmd(t *testing.T, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	msg := cmd()
	switch m := msg.(type) {
	case nil, noopMsg, spinner.TickMsg:
		return nil
	case tea.BatchMsg:
		var out []tea.Msg
		for _, sub := range m {
			out = append(out, runImmediateCmd(t, sub)...)
		}
		return out
	default:
		return []tea.Msg{msg}
	}
}

func hasQuitMsg(msgs []tea.Msg) bool {
	for _, msg := range msgs {
		if _, ok := msg.(tea.QuitMsg); ok {
			return true
		}
	}
	return false
}

func keyRune(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: r, Text: string(r)}
}

func typeString(t *testing.T, m tuiModel, s string) tuiModel {
	t.Helper()
	for _, r := range s {
		m, _ = stepModel(t, m, keyRune(r))
	}
	return m
}

func TestKeyMultilineNewlineAndPasteNotSubmit(t *testing.T) {
	m := newUnitModel(t, false)
	// Ctrl+J 换行
	m = typeString(t, m, "第一行")
	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	m = typeString(t, m, "第二行")
	// Shift+Enter 换行
	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	m = typeString(t, m, "第三行")
	// 多行粘贴
	m, _ = stepModel(t, m, tea.PasteMsg{Content: "\n粘贴A\n粘贴B"})

	want := "第一行\n第二行\n第三行\n粘贴A\n粘贴B"
	if m.input.Value() != want {
		t.Fatalf("输入框内容 = %q, want %q", m.input.Value(), want)
	}
	if m.running || len(m.history) != 0 {
		t.Fatalf("编辑期间不应提交：running=%v history=%v", m.running, m.history)
	}
}

func TestKeyEnterSlashAndSubmitResetsInput(t *testing.T) {
	m := newUnitModel(t, true)
	var buf strings.Builder
	m.out = &buf

	m.input.SetValue("/model glm-x")
	m, cmd := stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	for _, out := range runImmediateCmd(t, cmd) {
		_ = out
	}
	if m.modelOverride != "glm-x" || m.input.Value() != "" {
		t.Fatalf("modelOverride=%q input=%q", m.modelOverride, m.input.Value())
	}
	if !strings.Contains(buf.String(), "模型已设为 glm-x") {
		t.Fatalf("缺少模型设置提示：%s", buf.String())
	}

	// 普通消息：输入清空并进入 running（不执行网络 cmd，避免测试发起请求）。
	m.input.SetValue("  你好  ")
	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.input.Value() != "" || !m.running || len(m.history) != 1 || m.history[0] != "你好" {
		t.Fatalf("提交后输入框/状态/历史不符：input=%q running=%v history=%v", m.input.Value(), m.running, m.history)
	}
}

func TestInputHistoryNavigation(t *testing.T) {
	m := newUnitModel(t, false)
	m.history = []string{"第一条", "第二条"}
	m.histIdx = len(m.history)
	m.input.SetValue("草稿")
	m.input.CursorEnd()

	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.input.Value() != "第二条" {
		t.Fatalf("up1 = %q", m.input.Value())
	}
	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.input.Value() != "第一条" {
		t.Fatalf("up2 = %q", m.input.Value())
	}
	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.input.Value() != "第一条" {
		t.Fatalf("up at oldest = %q", m.input.Value())
	}
	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.input.Value() != "第二条" {
		t.Fatalf("down1 = %q", m.input.Value())
	}
	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.input.Value() != "草稿" {
		t.Fatalf("down back to draft = %q, want 草稿", m.input.Value())
	}
}

func TestInterruptSemanticsAndStaleStreamIgnored(t *testing.T) {
	var stopCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/stop") {
			stopCount.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	_, key, _ := testCredential()
	c, err := NewClient(srv.URL, key)
	if err != nil {
		t.Fatal(err)
	}

	m := newUnitModel(t, true)
	m.client = c
	m.sessionID = "s-run"
	m.running = true
	m.curText = []byte("半截回复")
	_, cancel := context.WithCancel(context.Background())
	m.streamCancel = cancel
	m.queue = []string{"排队内容"}
	seqBefore := m.streamSeq

	// 运行中收到 Ctrl-C 信号：停止本轮、清排队、调 /stop，不退出 TUI。
	m, cmd := stepModel(t, m, signalMsg{sig: os.Interrupt})
	msgs := runImmediateCmd(t, cmd)
	if hasQuitMsg(msgs) {
		t.Fatal("运行中 Ctrl-C 不应退出 TUI")
	}
	if m.running || len(m.queue) != 0 || m.streamSeq <= seqBefore {
		t.Fatalf("中断后状态不符：running=%v queue=%v seq=%d->%d", m.running, m.queue, seqBefore, m.streamSeq)
	}
	if stopCount.Load() != 1 {
		t.Fatalf("/stop 调用次数 = %d, want 1", stopCount.Load())
	}
	// 过期流事件（seq 为中断前旧 seq）必须被忽略，不能污染状态或重新进入 running。
	m, _ = stepModel(t, m, streamBatchMsg{seq: seqBefore, events: []Event{{Name: "MESSAGE_DELTA", Data: []byte(`{"delta":"迟到帧"}`)}}, closed: true})
	if len(m.curText) != 0 || m.running {
		t.Fatalf("过期流事件未被忽略：curText=%q running=%v", m.curText, m.running)
	}

	// 空闲 Ctrl-C 按键 → 退出。
	m, cmd = stepModel(t, m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	msgs = runImmediateCmd(t, cmd)
	if !hasQuitMsg(msgs) {
		t.Fatal("空闲 Ctrl-C 应返回 tea.Quit")
	}
}

func TestSessionEventsReasoningRetryToolsAndMultiMessage(t *testing.T) {
	m := newUnitModel(t, true)
	m.running = true
	var blocks []string

	m.applyEvent(Event{Name: "MESSAGE_RETRY", Data: []byte(`{"attempt":2,"max_attempts":3,"retry_reason":"EOF"}`)}, &blocks)
	if !strings.Contains(m.retryNote, "(2/3)") || !strings.Contains(m.retryNote, "EOF") {
		t.Fatalf("retryNote = %q", m.retryNote)
	}
	m.applyEvent(Event{Name: "MESSAGE_DELTA", Data: []byte(`{"message_id":"m1","kind":"reasoning","delta":"先想一下"}`)}, &blocks)
	m.applyEvent(Event{Name: "MESSAGE_DELTA", Data: []byte(`{"message_id":"m1","kind":"text","delta":"结论一"}`)}, &blocks)
	if m.retryNote != "" {
		t.Fatalf("delta 后 retryNote 应清空：%q", m.retryNote)
	}
	if string(m.curReason) != "先想一下" || string(m.curText) != "结论一" {
		t.Fatalf("reason/text 分离失败：%q / %q", m.curReason, m.curText)
	}

	// 工具调用：同一 id 同一 status 重复帧只播报一次开始。
	toolStart := Event{Name: "MESSAGE_STATE", Data: []byte(`{"message":{"id":"t1","role":"tool","tool_call_type":"exec","arguments":"{\"cmd\":\"ls\"}","status":"pending"}}`)}
	m.applyEvent(toolStart, &blocks)
	m.applyEvent(toolStart, &blocks)
	m.applyEvent(Event{Name: "MESSAGE_STATE", Data: []byte(`{"message":{"id":"t1","role":"tool","tool_call_type":"exec","status":"completed"}}`)}, &blocks)
	toolLines := 0
	for _, b := range blocks {
		if strings.Contains(b, "▸ exec") {
			toolLines++
		}
	}
	if toolLines != 1 {
		t.Fatalf("工具开始行应只出现 1 次，实际 %d：%v", toolLines, blocks)
	}
	m.applyEvent(Event{Name: "MESSAGE_STATE", Data: []byte(`{"message":{"id":"t1","role":"tool","tool_call_type":"exec","status":"waiting"}}`)}, &blocks)
	m.applyEvent(Event{Name: "MESSAGE_STATE", Data: []byte(`{"message":{"id":"t1","role":"tool","tool_call_type":"exec","status":"waiting"}}`)}, &blocks)
	waitLines := 0
	for _, b := range blocks {
		if strings.Contains(b, "等待审批") {
			waitLines++
		}
	}
	if waitLines != 1 {
		t.Fatalf("等待审批提示应只出现 1 次：%v", blocks)
	}

	// 下一轮 assistant 消息 ID 变化：前一条先固化到 blocks，当前缓冲切换到新消息。
	beforeLen := len(blocks)
	m.applyEvent(Event{Name: "MESSAGE_DELTA", Data: []byte(`{"message_id":"m2","kind":"text","delta":"结论二"}`)}, &blocks)
	if len(blocks) <= beforeLen {
		t.Fatal("message_id 切换未固化前一条 assistant 块")
	}
	foundPrev := false
	for _, b := range blocks[beforeLen:] {
		if strings.Contains(b, "结论一") && strings.Contains(b, "先想一下") {
			foundPrev = true
		}
	}
	if !foundPrev || string(m.curText) != "结论二" {
		t.Fatalf("前块固化/新块切换异常：foundPrev=%v curText=%q", foundPrev, m.curText)
	}

	// 权威 MESSAGE_STATE 快照覆盖（防 NATS 丢帧后正文缺字）。
	m.applyEvent(Event{Name: "MESSAGE_STATE", Data: []byte(`{"message":{"id":"m2","role":"assistant","status":"completed","content":"结论二（完整）"}}`)}, &blocks)
	if string(m.curText) != "结论二（完整）" {
		t.Fatalf("终态快照未覆盖 curText：%q", m.curText)
	}

	// 嵌套 SESSION_STATE 错误去重。
	sessErr := Event{Name: "SESSION_STATE", Data: []byte(`{"session":{"status":"error","last_error":"额度不足"}}`)}
	prevBlocks := len(blocks)
	m.applyEvent(sessErr, &blocks)
	m.applyEvent(sessErr, &blocks)
	errLines := 0
	for _, b := range blocks[prevBlocks:] {
		if strings.Contains(b, "额度不足") {
			errLines++
		}
	}
	if errLines != 1 {
		t.Fatalf("SESSION_STATE 错误应只展示 1 次：%d", errLines)
	}
}

func TestAgentPickerFilterSelectEscAndPipeFallback(t *testing.T) {
	m := newUnitModel(t, false)
	m.handleSlash("/agents")
	if !m.pickerOpen {
		t.Fatal("/agents 无参数应打开选择器")
	}
	v := m.View()
	if !strings.Contains(v.Content, "测试 Agent") || !strings.Contains(v.Content, "代码 Agent") || !strings.Contains(v.Content, "[当前]") {
		t.Fatalf("选择器视图缺少条目或当前标记：\n%s", v.Content)
	}
	if v.Cursor == nil {
		t.Fatal("选择器应显示过滤框硬件光标")
	}

	// 输入过滤关键字（按 id 过滤 a2）
	m = typeString(t, m, "a2")
	items := m.filteredPickerItems()
	if len(items) != 1 || items[0].id != "a2" {
		t.Fatalf("过滤结果不符：%+v", items)
	}
	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.pickerOpen || m.agentID != "a2" || m.sessionID != "" {
		t.Fatalf("选择 agent 后状态不符：open=%v agent=%q sid=%q", m.pickerOpen, m.agentID, m.sessionID)
	}

	// Esc 取消不改选择
	m.openAgentPicker()
	m = typeString(t, m, "测试")
	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.pickerOpen || m.agentID != "a2" {
		t.Fatalf("Esc 应取消选择器且不修改 agent：open=%v id=%s", m.pickerOpen, m.agentID)
	}

	// plain 模式回退为文本列表
	pm := newUnitModel(t, true)
	var buf strings.Builder
	pm.out = &buf
	cmd := pm.handleSlash("/agents")
	runImmediateCmd(t, cmd)
	if pm.pickerOpen || !strings.Contains(buf.String(), "测试 Agent") {
		t.Fatalf("plain 模式 /agents 应输出文本列表：%s", buf.String())
	}
}

func TestSessionsPickerAndNumeric(t *testing.T) {
	m := newUnitModel(t, false)
	sessions := []Session{{ID: "s-1", Title: "会话一"}, {ID: "s-2", Title: ""}}
	cmd := m.handleSessionsLoaded(sessionsLoadedMsg{sessions: sessions, arg: ""})
	if cmd != nil || !m.pickerOpen || len(m.pickerItems) != 2 || m.pickerItems[1].title != "（无标题）" {
		t.Fatalf("会话选择器打开异常：open=%v items=%+v", m.pickerOpen, m.pickerItems)
	}
	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = stepModel(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.sessionID != "s-2" {
		t.Fatalf("选择第二个会话后 sessionID = %q, want s-2", m.sessionID)
	}

	// 带编号参数：handleSessionsLoaded 直接切换
	m2 := newUnitModel(t, true)
	var buf strings.Builder
	m2.out = &buf
	cmd = m2.handleSessionsLoaded(sessionsLoadedMsg{sessions: sessions, arg: "1"})
	runImmediateCmd(t, cmd)
	if m2.sessionID != "s-1" || !strings.Contains(buf.String(), "续聊会话 s-1") {
		t.Fatalf("编号选择会话异常：sid=%q out=%q", m2.sessionID, buf.String())
	}

	// 越界提示
	cmd = m2.handleSessionsLoaded(sessionsLoadedMsg{sessions: sessions, arg: "9"})
	runImmediateCmd(t, cmd)
	if !strings.Contains(buf.String(), "编号超出范围：9") {
		t.Fatalf("越界提示缺失：%s", buf.String())
	}
}

func TestQueueSubmitsInOrderAndFinishClearsRunning(t *testing.T) {
	m := newUnitModel(t, false)
	m.client = &Client{BaseURL: "http://127.0.0.1:1"}
	m.submitUserText("第一问")
	if !m.running || len(m.queue) != 0 {
		t.Fatalf("第一问应进入运行：running=%v q=%v", m.running, m.queue)
	}
	m.submitUserText("第二问")
	if !m.running || len(m.queue) != 1 || m.queue[0] != "第二问" {
		t.Fatalf("运行中提交应排队：running=%v q=%v", m.running, m.queue)
	}

	blocks := []string{}
	next := m.finishTurn(&blocks)
	if next == nil {
		t.Fatal("有排队输入时 finishTurn 应返回下一轮启动命令")
	}
	if !m.running || len(m.queue) != 0 {
		t.Fatalf("finishTurn 应自动开始下一轮：running=%v q=%v", m.running, m.queue)
	}
	joined := strings.Join(blocks, "\n")
	if !strings.Contains(joined, "第二问") {
		t.Fatalf("下一轮用户块未进入输出块：%s", joined)
	}

	// 无排队时收尾应回到空闲并取消流上下文。
	m.pipeDone = false
	m.streamCancel = nil
	blocks = nil
	next = m.finishTurn(&blocks)
	if next != nil || m.running {
		t.Fatalf("无排队收尾应空闲且不额外启动命令：running=%v next=%v", m.running, next)
	}
}

func TestViewInlineBoundsCursorAndNarrowTerminal(t *testing.T) {
	m := newUnitModel(t, false)
	m.running = true
	m.liveRendered = strings.Repeat("很长的代码行"+strings.Repeat("界", 30)+"\n", 80) + strings.Repeat("x", 300)

	for _, size := range [][2]int{{40, 14}, {15, 10}, {100, 24}} {
		m, _ = stepModel(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		v := m.View()
		if v.AltScreen {
			t.Fatal("inline 模式不应启用 AltScreen")
		}
		lines := strings.Split(v.Content, "\n")
		if len(lines) > size[1] {
			t.Fatalf("窗口 %v：View 行数 %d 超过终端高度", size, len(lines))
		}
		for i, ln := range lines {
			if w := ansi.StringWidth(ln); w > size[0] {
				t.Fatalf("窗口 %v：第 %d 行宽 %d 超过终端宽度", size, i, w)
			}
		}
		if v.Cursor == nil {
			t.Fatalf("窗口 %v：输入框聚焦时应提供真实光标", size)
		}
		if v.Cursor.Position.Y >= len(lines) || v.Cursor.Position.Y < 0 {
			t.Fatalf("窗口 %v：光标行号越界 %d（共 %d 行）", size, v.Cursor.Position.Y, len(lines))
		}
	}

	// 光标应落在输入框所在的行（光标前包含提示符 › 所在行，即倒数第 3 行：sep + input(1) + status + help 布局中 input 行）
	// 打开选择器后光标移动到过滤行。
	m.pickerOpen = true
	m.openAgentPicker()
	v := m.View()
	if v.Cursor == nil || !strings.Contains(strings.Split(v.Content, "\n")[v.Cursor.Position.Y], "过滤:") {
		t.Fatalf("选择器光标不在过滤行：cursor=%+v\n%s", v.Cursor, v.Content)
	}
}

func TestStatusBarShowsModelTokensAndRetry(t *testing.T) {
	m := newUnitModel(t, false)
	m.modelOverride = "my-model"
	m.totalTokens = 1234
	m.running = true
	m.retryNote = "上游重试中 (1/3)"
	m.queue = []string{"q1", "q2"}
	s := ansi.Strip(m.statusBar())
	if !strings.Contains(s, "my-model") || !strings.Contains(s, "1234 tok") || !strings.Contains(s, "上游重试中") || !strings.Contains(s, "排队 2") {
		t.Fatalf("状态栏信息不全：%q", s)
	}
	if m.displayModel() != "my-model" {
		t.Fatalf("displayModel = %q", m.displayModel())
	}
	m.modelOverride = ""
	m.effectiveModel = "glm-real"
	if m.displayModel() != "glm-real" {
		t.Fatalf("effectiveModel 未生效：%q", m.displayModel())
	}
}
