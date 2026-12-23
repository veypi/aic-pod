package interact

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
)

const (
	liveFlushInterval     = 50 * time.Millisecond
	maxInputVisibleHeight = 6
	maxInputContentHeight = 400
	maxPickerRows         = 8
	maxHistoryEntries     = 200
)

type modelInit struct {
	ctx        context.Context
	client     *Client
	agents     []Agent
	agentID    string
	agentName  string
	sessionID  string
	plain      bool // 非 TTY 输出：不绘制动态界面，纯文本输出到 out
	pipeIn     bool // 非 TTY 输入：按行顺序读取并提交，EOF 后队列清空即退出
	pipeReader *bufio.Reader
	out        io.Writer
}

type pickerItem struct {
	id     string
	title  string
	desc   string
	active bool
}

// tuiModel 是 inline Bubble Tea 模型。网络请求全部放在异步 tea.Cmd 中执行，
// Update 只处理消息与本地状态；View 不做 Markdown 排版等重计算。
type tuiModel struct {
	ctx    context.Context
	client *Client
	plain  bool
	out    io.Writer

	agents         []Agent
	agentID        string
	agentName      string
	sessionID      string
	modelOverride  string // /model 显式设置的覆盖值
	effectiveModel string // 平台 accepted / SESSION_STATE 回传的实际模型
	sessionStatus  string
	totalTokens    int64
	width          int
	height         int

	input   textarea.Model
	spinner spinner.Model

	running      bool
	streamSeq    int // 每次开新轮/中断递增；过期 goroutine 回包按 seq 丢弃
	events       <-chan Event
	streamCancel context.CancelFunc
	queue        []string
	curMsgID     string
	curText      []byte
	curReason    []byte
	liveDirty    bool
	liveTick     bool // 是否已有待触发的 liveFlush 定时器
	liveRendered string
	retryNote    string
	lastSessErr  string
	errShown     map[string]bool
	toolStatus   map[string]string
	toolStarted  map[string]bool

	md      *glamour.TermRenderer
	mdWidth int

	history   []string
	histIdx   int
	histDraft string

	pipeIn     bool
	pipeReader *bufio.Reader
	pipeDone   bool

	pickerOpen   bool
	pickerKind   string // "agent" | "session"
	pickerTitle  string
	pickerItems  []pickerItem
	pickerCursor int // 过滤后切片里的下标
	pickerOffset int // 可见窗口起始下标
	pickerInput  textinput.Model

	loadingSessions bool
}

func newTUIModel(in modelInit) tuiModel {
	ta := textarea.New()
	ta.SetVirtualCursor(false) // 用真实硬件光标，保证中文输入法候选框位置正确
	ta.ShowLineNumbers = false
	ta.Prompt = "› "
	ta.Placeholder = "输入消息，Enter 发送…"
	ta.CharLimit = 0
	ta.DynamicHeight = true
	ta.MinHeight = 1
	ta.MaxHeight = maxInputVisibleHeight
	ta.MaxContentHeight = maxInputContentHeight
	ta.KeyMap.InsertNewline = key.NewBinding(
		key.WithKeys("shift+enter", "ctrl+j", "alt+enter"),
		key.WithHelp("shift+enter", "换行"),
	)
	ts := textarea.DefaultDarkStyles()
	ts.Focused.CursorLine = lipgloss.NewStyle()
	ts.Focused.Prompt = lipgloss.NewStyle().Foreground(accentColor)
	ts.Focused.Placeholder = lipgloss.NewStyle().Foreground(faintColor)
	ta.SetStyles(ts)
	_ = ta.Focus()
	ta.SetWidth(80)

	pi := textinput.New()
	pi.SetVirtualCursor(false)
	pi.Prompt = ""
	pi.Placeholder = "输入关键字过滤…"
	pi.CharLimit = 0
	pi.SetWidth(60)

	sp := spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(lipgloss.NewStyle().Foreground(accentColor)))

	return tuiModel{
		ctx:         in.ctx,
		client:      in.client,
		plain:       in.plain,
		out:         in.out,
		agents:      in.agents,
		agentID:     in.agentID,
		agentName:   in.agentName,
		sessionID:   in.sessionID,
		width:       80,
		height:      30,
		input:       ta,
		spinner:     sp,
		histIdx:     0,
		pipeIn:      in.pipeIn,
		pipeReader:  in.pipeReader,
		pickerInput: pi,
	}
}

// ---- 消息类型与异步命令 ----

type noopMsg struct{}

type signalMsg struct{ sig os.Signal }

type pipeLineMsg struct {
	line string
	err  error
}

type streamStartedMsg struct {
	seq    int
	events <-chan Event
	err    error
}

type streamBatchMsg struct {
	seq    int
	events []Event
	closed bool
}

type liveFlushMsg struct{ seq int }

type sessionsLoadedMsg struct {
	sessions []Session
	arg      string
	err      error
}

func readPipeLineCmd(r *bufio.Reader) tea.Cmd {
	return func() tea.Msg {
		line, err := r.ReadString('\n')
		return pipeLineMsg{line: strings.TrimRight(line, "\r\n"), err: err}
	}
}

func submitStreamCmd(ctx context.Context, seq int, c *Client, req SubmitRequest) tea.Cmd {
	return func() tea.Msg {
		events, err := c.SubmitStream(ctx, req)
		return streamStartedMsg{seq: seq, events: events, err: err}
	}
}

// readEventsCmd 阻塞等第一帧，随后非阻塞排空当前已到达的帧（上限 128 帧）一起送回，
// 降低高频 delta 下的 Update 次数。channel 关闭时与最后一帧一起以 closed=true 返回。
func readEventsCmd(seq int, ch <-chan Event) tea.Cmd {
	return func() tea.Msg {
		first, ok := <-ch
		if !ok {
			return streamBatchMsg{seq: seq, closed: true}
		}
		batch := []Event{first}
		closed := false
	drain:
		for len(batch) < 128 {
			select {
			case ev, ok := <-ch:
				if !ok {
					closed = true
					break drain
				}
				batch = append(batch, ev)
			default:
				break drain
			}
		}
		return streamBatchMsg{seq: seq, events: batch, closed: closed}
	}
}

func listSessionsCmd(ctx context.Context, c *Client, arg string) tea.Cmd {
	return func() tea.Msg {
		sessions, err := c.ListSessions(ctx)
		return sessionsLoadedMsg{sessions: sessions, arg: arg, err: err}
	}
}

func liveFlushCmd(seq int) tea.Cmd {
	return tea.Tick(liveFlushInterval, func(time.Time) tea.Msg {
		return liveFlushMsg{seq: seq}
	})
}

func (m tuiModel) Init() tea.Cmd {
	if m.pipeIn && m.pipeReader != nil {
		return readPipeLineCmd(m.pipeReader)
	}
	return nil
}

// ---- Update ----

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case noopMsg:
		return m, nil

	case tea.WindowSizeMsg:
		m.width = max(1, msg.Width)
		m.height = max(4, msg.Height)
		m.layoutWidgets()
		m.rebuildLive()
		return m, nil

	case signalMsg:
		if msg.sig == syscall.SIGTERM {
			m.abandonLocalStream()
			return m, tea.Quit
		}
		return m, m.interrupt()

	case pipeLineMsg:
		return m.handlePipeLine(msg)

	case streamStartedMsg:
		if msg.seq != m.streamSeq {
			return m, nil
		}
		if msg.err != nil {
			blocks := m.errorBlocks(msg.err)
			next := m.finishTurn(&blocks)
			return m, m.composeCmd(blocks, next)
		}
		m.events = msg.events
		return m, readEventsCmd(m.streamSeq, m.events)

	case streamBatchMsg:
		if msg.seq != m.streamSeq {
			return m, nil
		}
		var blocks []string
		for _, ev := range msg.events {
			m.applyEvent(ev, &blocks)
		}
		var sideCmds []tea.Cmd
		var follow tea.Cmd
		if msg.closed {
			follow = m.finishTurn(&blocks)
		} else {
			// 继续拉下一批事件（流生命周期内必须一直保持一个有且仅有一个读循环）。
			sideCmds = append(sideCmds, readEventsCmd(m.streamSeq, m.events))
			if m.liveDirty {
				sideCmds = append(sideCmds, m.scheduleLive()...)
			}
		}
		base := m.composeCmd(blocks, follow)
		if base != nil {
			sideCmds = append([]tea.Cmd{base}, sideCmds...)
		}
		return m, tea.Batch(sideCmds...)

	case liveFlushMsg:
		if msg.seq != m.streamSeq {
			return m, nil
		}
		m.liveTick = false
		if m.liveDirty {
			m.rebuildLive()
		}
		return m, nil

	case spinner.TickMsg:
		if m.running || m.loadingSessions {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}
		// 空闲时不推进 spinner，停止 tick 链（无后台空转）。
		return m, nil

	case sessionsLoadedMsg:
		m.loadingSessions = false
		return m, m.handleSessionsLoaded(msg)

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.PasteMsg:
		if m.pickerOpen {
			return m, m.pastePicker(msg)
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd

	default:
		if !m.pickerOpen {
			// 转发 textarea 内部异步消息（如剪贴板粘贴结果）。
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
		return m, nil
	}
}

func (m tuiModel) handlePipeLine(msg pipeLineMsg) (tuiModel, tea.Cmd) {
	var cmds []tea.Cmd
	if msg.line != "" {
		if strings.HasPrefix(msg.line, "/") {
			cmds = append(cmds, m.handleSlash(msg.line))
		} else {
			cmds = append(cmds, m.submitUserText(msg.line))
		}
	}
	if msg.err != nil {
		if !errors.Is(msg.err, io.EOF) && !errors.Is(msg.err, context.Canceled) {
			cmds = append(cmds, m.emitCmd([]string{m.formatNotice("err", msg.err.Error())}))
		}
		m.pipeDone = true
		if !m.running && len(m.queue) == 0 {
			cmds = append(cmds, tea.Quit)
		}
		return m, tea.Batch(cmds...)
	}
	if m.pipeReader != nil {
		cmds = append(cmds, readPipeLineCmd(m.pipeReader))
	}
	return m, tea.Batch(cmds...)
}

// ---- 流生命周期 ----

func (m *tuiModel) beginTurn(text string) (blocks []string, cmd tea.Cmd) {
	sctx, cancel := context.WithCancel(m.ctx)
	m.streamSeq++
	seq := m.streamSeq
	m.running = true
	m.events = nil
	m.streamCancel = cancel
	m.curMsgID = ""
	m.curText = nil
	m.curReason = nil
	m.liveDirty = false
	m.liveRendered = ""
	m.liveTick = false
	m.retryNote = ""
	m.lastSessErr = ""
	m.errShown = make(map[string]bool)
	m.toolStatus = make(map[string]string)
	m.toolStarted = make(map[string]bool)

	req := SubmitRequest{
		SessionID: m.sessionID,
		AgentID:   m.agentID,
		Model:     m.modelOverride,
		Input:     []InputItem{{Type: "text", Text: text}},
	}
	blocks = append(blocks, m.formatUserBlock(text))
	cmd = tea.Batch(submitStreamCmd(sctx, seq, m.client, req), m.spinner.Tick)
	return blocks, cmd
}

// finishTurn 在流 EOF（服务端发完 session.done 并关闭 HTTP body）后收尾：
// 固化当前 assistant 消息到 scrollback，按需自动提交排队输入或退出。
func (m *tuiModel) finishTurn(blocks *[]string) tea.Cmd {
	if s := m.formatAssistantBlock(); s != "" {
		*blocks = append(*blocks, s)
	}
	m.clearTurnState()
	saveSelection(Selection{AgentID: m.agentID, SessionID: m.sessionID})

	if len(m.queue) > 0 {
		nextText := m.queue[0]
		m.queue = m.queue[1:]
		nb, cmd := m.beginTurn(nextText)
		*blocks = append(*blocks, nb...)
		return cmd
	}
	if m.pipeDone {
		return tea.Quit
	}
	return nil
}

func (m *tuiModel) clearTurnState() {
	if m.streamCancel != nil {
		m.streamCancel()
		m.streamCancel = nil
	}
	m.events = nil
	m.running = false
	m.streamSeq++
	m.liveDirty = false
	m.liveRendered = ""
	m.liveTick = false
	m.retryNote = ""
}

// abandonLocalStream 本地放弃当前流（切会话/切 agent/退出），不停止平台侧会话。
func (m *tuiModel) abandonLocalStream() {
	m.clearTurnState()
	m.queue = nil
	m.curMsgID = ""
	m.curText = nil
	m.curReason = nil
	m.toolStatus = nil
	m.toolStarted = nil
}

// interrupt Ctrl-C / Esc / SIGINT：运行中停止平台会话并断流；空闲退出。
func (m *tuiModel) interrupt() tea.Cmd {
	if !m.running {
		m.abandonLocalStream()
		return tea.Quit
	}
	var blocks []string
	if s := m.formatAssistantBlock(); s != "" {
		blocks = append(blocks, s)
	}
	sid := m.sessionID
	m.clearTurnState()
	m.queue = nil
	m.curMsgID = ""
	m.curText = nil
	m.curReason = nil
	blocks = append(blocks, m.formatNotice("info", "已停止本轮（排队输入已清空）"))

	cmds := []tea.Cmd{m.emitCmd(blocks)}
	if sid != "" {
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = m.client.StopSession(ctx, sid)
			return noopMsg{}
		})
	}
	return tea.Batch(cmds...)
}

func (m *tuiModel) applyEvent(ev Event, blocks *[]string) {
	switch ev.Name {
	case "session.accepted":
		var p struct {
			Accepted struct {
				SessionID string `json:"session_id"`
				Model     string `json:"model"`
			} `json:"accepted"`
		}
		if json.Unmarshal(ev.Data, &p) == nil {
			if p.Accepted.SessionID != "" {
				m.sessionID = p.Accepted.SessionID
				saveSelection(Selection{AgentID: m.agentID, SessionID: m.sessionID})
			}
			if p.Accepted.Model != "" {
				m.effectiveModel = p.Accepted.Model
			}
		}

	case "MESSAGE_DELTA":
		var p struct {
			Kind      string `json:"kind"`
			Delta     string `json:"delta"`
			MessageID string `json:"message_id"`
		}
		if json.Unmarshal(ev.Data, &p) != nil {
			return
		}
		m.retryNote = ""
		if p.Delta == "" {
			return
		}
		if p.MessageID != "" && m.curMsgID != "" && p.MessageID != m.curMsgID {
			m.flushCurrentAssistant(blocks)
		}
		if m.curMsgID == "" {
			m.curMsgID = p.MessageID
		}
		switch p.Kind {
		case "reasoning":
			m.curReason = append(m.curReason, p.Delta...)
			m.liveDirty = true
		case "", "text":
			m.curText = append(m.curText, p.Delta...)
			m.liveDirty = true
		}

	case "MESSAGE_RETRY":
		var p struct {
			Attempt     int    `json:"attempt"`
			MaxAttempts int    `json:"max_attempts"`
			RetryReason string `json:"retry_reason"`
		}
		if json.Unmarshal(ev.Data, &p) != nil {
			return
		}
		note := "上游重试中"
		if p.MaxAttempts > 0 {
			note += fmt.Sprintf(" (%d/%d)", p.Attempt, p.MaxAttempts)
		} else if p.Attempt > 0 {
			note += fmt.Sprintf(" (%d)", p.Attempt)
		}
		if p.RetryReason != "" {
			note += "：" + compactPreview(p.RetryReason, 50)
		}
		m.retryNote = note

	case "MESSAGE_STATE":
		m.retryNote = ""
		var p struct {
			Message *struct {
				ID               string `json:"id"`
				Role             string `json:"role"`
				Status           string `json:"status"`
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				ErrorMessage     string `json:"error_message"`
				ToolCallType     string `json:"tool_call_type"`
				Arguments        string `json:"arguments"`
			} `json:"message"`
		}
		if json.Unmarshal(ev.Data, &p) != nil || p.Message == nil {
			return
		}
		msg := *p.Message
		switch msg.Role {
		case "tool":
			m.applyToolState(msg.ID, msg.ToolCallType, msg.Status, msg.Arguments, msg.ErrorMessage, msg.Content, blocks)
		case "assistant":
			if msg.ID != "" && msg.ID != m.curMsgID {
				m.flushCurrentAssistant(blocks)
				m.curMsgID = msg.ID
			}
			if isTerminalMsgStatus(msg.Status) {
				if msg.Content != "" {
					m.curText = append(m.curText[:0], msg.Content...)
				}
				if msg.ReasoningContent != "" {
					m.curReason = append(m.curReason[:0], msg.ReasoningContent...)
				}
				if msg.Status == "error" {
					errText := msg.ErrorMessage
					if errText == "" {
						errText = msg.Content
					}
					m.appendErrorOnce(blocks, errText)
				}
			}
			m.liveDirty = true
		}

	case "SESSION_STATE":
		var p struct {
			Session *struct {
				Status     string `json:"status"`
				LastError  string `json:"last_error"`
				Model      string `json:"model"`
				TotalToken int64  `json:"total_tokens"`
			} `json:"session"`
		}
		if json.Unmarshal(ev.Data, &p) != nil || p.Session == nil {
			return
		}
		m.sessionStatus = p.Session.Status
		if p.Session.Model != "" {
			m.effectiveModel = p.Session.Model
		}
		if p.Session.TotalToken > 0 {
			m.totalTokens = p.Session.TotalToken
		}
		if p.Session.Status == "error" && p.Session.LastError != "" && p.Session.LastError != m.lastSessErr {
			m.lastSessErr = p.Session.LastError
			*blocks = append(*blocks, m.formatNotice("err", p.Session.LastError))
		}
	}
}

func isTerminalMsgStatus(s string) bool {
	switch s {
	case "completed", "error", "stop", "rejected":
		return true
	}
	return false
}

func (m *tuiModel) appendErrorOnce(blocks *[]string, text string) {
	text = strings.TrimSpace(text)
	if text == "" || m.errShown[text] {
		return
	}
	if m.errShown == nil {
		m.errShown = make(map[string]bool)
	}
	m.errShown[text] = true
	*blocks = append(*blocks, m.formatNotice("err", text))
}

func (m *tuiModel) flushCurrentAssistant(blocks *[]string) {
	if s := m.formatAssistantBlock(); s != "" {
		*blocks = append(*blocks, s)
	}
	m.curMsgID = ""
	m.curText = nil
	m.curReason = nil
	m.liveRendered = ""
	m.liveDirty = true
}

func (m *tuiModel) applyToolState(id, name, status, args, errMsg, content string, blocks *[]string) {
	if id == "" {
		return
	}
	if name == "" {
		name = "tool"
	}
	if m.toolStatus == nil {
		m.toolStatus = make(map[string]string)
	}
	if m.toolStatus[id] == status {
		return
	}
	m.toolStatus[id] = status

	switch status {
	case "pending", "executing":
		if m.toolStarted[id] {
			return
		}
		if m.toolStarted == nil {
			m.toolStarted = make(map[string]bool)
		}
		m.toolStarted[id] = true
		detail := strings.TrimSpace(args)
		limit := max(16, m.width-16-ansiWidth(name))
		argsPreview := ""
		if detail != "" && detail != "{}" {
			argsPreview = compactPreview(detail, limit)
		}
		if m.plain {
			line := "▸ " + name
			if argsPreview != "" {
				line += "  " + argsPreview
			}
			*blocks = append(*blocks, line)
		} else {
			line := lipgloss.NewStyle().Foreground(accentColor).Render("▸ " + name)
			if argsPreview != "" {
				line += "  " + lipgloss.NewStyle().Foreground(dimColor).Render(argsPreview)
			}
			*blocks = append(*blocks, line)
		}
	case "waiting":
		*blocks = append(*blocks, m.formatNotice("warn", name+" 等待审批（请在平台会话页处理）"))
	case "error", "rejected":
		detail := errMsg
		if detail == "" {
			detail = content
		}
		limit := max(20, m.width-24)
		text := name
		if detail != "" {
			text += "：" + compactPreview(detail, limit)
		}
		*blocks = append(*blocks, m.formatNotice("err", text))
	}
}

func (m *tuiModel) rebuildLive() {
	parts := make([]string, 0, 2)
	if r := m.formatReasoningBlock(string(m.curReason)); r != "" {
		parts = append(parts, r)
	}
	if s := m.renderMarkdown(string(m.curText)); s != "" {
		parts = append(parts, s)
	}
	m.liveRendered = strings.Join(parts, "\n\n")
	m.liveDirty = false
}

func (m *tuiModel) scheduleLive() []tea.Cmd {
	if !m.liveDirty || m.liveTick {
		return nil
	}
	m.liveTick = true
	return []tea.Cmd{liveFlushCmd(m.streamSeq)}
}

func (m *tuiModel) errorBlocks(err error) []string {
	blocks := []string{m.formatNotice("err", err.Error())}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if hint := apiErr.Hint(); hint != "" {
			blocks = append(blocks, m.formatNotice("info", hint))
		}
	}
	return blocks
}

// ---- 输出命令 ----

func (m tuiModel) emitCmd(blocks []string) tea.Cmd {
	clean := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if strings.TrimSpace(b) != "" {
			clean = append(clean, b)
		}
	}
	if len(clean) == 0 {
		return nil
	}
	if m.plain {
		target := m.out
		s := strings.Join(clean, "\n\n") + "\n\n"
		return func() tea.Msg {
			if target != nil {
				_, _ = io.WriteString(target, s)
			}
			return noopMsg{}
		}
	}
	return tea.Println(strings.Join(clean, "\n\n"))
}

func (m tuiModel) composeCmd(blocks []string, follow tea.Cmd) tea.Cmd {
	emit := m.emitCmd(blocks)
	if emit == nil {
		return follow
	}
	if follow == nil {
		return emit
	}
	return tea.Sequence(emit, follow)
}
