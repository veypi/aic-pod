package interact

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// ---- 按键与历史 ----

func (m tuiModel) handleKey(k tea.KeyPressMsg) (tuiModel, tea.Cmd) {
	if m.pickerOpen {
		return m.handlePickerKey(k)
	}

	switch k.String() {
	case "ctrl+c":
		return m, m.interrupt()

	case "esc":
		if m.running {
			return m, m.interrupt()
		}
		return m, nil

	case "enter":
		text := strings.TrimSpace(m.input.Value())
		if text == "" {
			return m, nil
		}
		m.input.Reset()
		m.histIdx = len(m.history)
		if strings.HasPrefix(text, "/") {
			return m, m.handleSlash(text)
		}
		return m, m.submitUserText(text)

	case "ctrl+d":
		if m.input.Value() == "" && !m.running {
			m.abandonLocalStream()
			return m, tea.Quit
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(k)
		return m, cmd

	case "up":
		if m.historyUp() {
			return m, nil
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(k)
		return m, cmd

	case "down":
		if m.historyDown() {
			return m, nil
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(k)
		return m, cmd
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	return m, cmd
}

func (m *tuiModel) layoutWidgets() {
	w := max(1, m.width)
	m.input.SetWidth(w)
	m.pickerInput.SetWidth(max(4, w-pickerLabelWidth()))
	m.liveDirty = true
}

func (m *tuiModel) historyUp() bool {
	if len(m.history) == 0 {
		return false
	}
	li := m.input.LineInfo()
	if m.input.Line() != 0 || li.RowOffset != 0 {
		return false
	}
	if m.histIdx >= len(m.history) {
		m.histDraft = m.input.Value()
		m.histIdx = len(m.history)
	}
	if m.histIdx == 0 {
		return true
	}
	m.histIdx--
	m.input.SetValue(m.history[m.histIdx])
	m.input.CursorEnd()
	return true
}

func (m *tuiModel) historyDown() bool {
	if m.histIdx >= len(m.history) {
		return false
	}
	li := m.input.LineInfo()
	lastLine := m.input.LineCount() - 1
	if m.input.Line() != lastLine || li.RowOffset < li.Height-1 {
		return false
	}
	m.histIdx++
	if m.histIdx >= len(m.history) {
		m.histIdx = len(m.history)
		m.input.SetValue(m.histDraft)
	} else {
		m.input.SetValue(m.history[m.histIdx])
	}
	m.input.CursorEnd()
	return true
}

func (m *tuiModel) pushHistory(text string) {
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "/") {
		return
	}
	if len(m.history) > 0 && m.history[len(m.history)-1] == text {
		return
	}
	m.history = append(m.history, text)
	if len(m.history) > maxHistoryEntries {
		m.history = m.history[len(m.history)-maxHistoryEntries:]
	}
	m.histIdx = len(m.history)
	m.histDraft = ""
}

func (m *tuiModel) submitUserText(text string) tea.Cmd {
	m.pushHistory(text)
	if m.running {
		m.queue = append(m.queue, text)
		note := fmt.Sprintf("已排队（第 %d 条，本轮结束后自动提交）：%s", len(m.queue), compactPreview(text, 60))
		return m.emitCmd([]string{m.formatNotice("info", note)})
	}
	blocks, cmd := m.beginTurn(text)
	return m.composeCmd(blocks, cmd)
}

// ---- 斜杠命令 ----

func (m *tuiModel) handleSlash(line string) tea.Cmd {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return nil
	}
	switch fields[0] {
	case "/quit", "/exit":
		m.abandonLocalStream()
		return tea.Quit

	case "/help":
		return m.emitCmd([]string{helpBlock()})

	case "/new":
		m.abandonLocalStream()
		m.sessionID = ""
		m.sessionStatus = ""
		m.effectiveModel = ""
		saveSelection(Selection{AgentID: m.agentID})
		return m.emitCmd([]string{m.formatNotice("info", "已开新会话")})

	case "/model":
		if len(fields) < 2 {
			return m.emitCmd([]string{m.formatNotice("info", "当前模型："+m.displayModel()+"（用法：/model <模型名>）")})
		}
		m.modelOverride = fields[1]
		return m.emitCmd([]string{m.formatNotice("info", "模型已设为 "+m.modelOverride)})

	case "/agents":
		if len(fields) >= 2 {
			return m.pickAgentArg(fields[1])
		}
		if m.plain || m.pipeIn {
			return m.emitCmd([]string{agentListText(m.agents, m.agentID)})
		}
		m.openAgentPicker()
		return nil

	case "/sessions":
		arg := ""
		if len(fields) >= 2 {
			arg = fields[1]
		}
		m.loadingSessions = true
		return tea.Batch(listSessionsCmd(m.ctx, m.client, arg), m.spinner.Tick)

	default:
		return m.emitCmd([]string{m.formatNotice("warn", "未知命令 "+fields[0]+"（输入 /help 查看命令）")})
	}
}

func helpBlock() string {
	return strings.Join([]string{
		"命令：",
		"  /new               开新会话",
		"  /agents [编号|id]   无参数弹出方向键选择列表；带参数直接切换 Agent",
		"  /sessions [编号|id] 无参数弹出方向键选择列表；带参数直接续聊指定会话",
		"  /model <模型名>     设置后续消息使用的模型（无参数查看当前模型）",
		"  /quit, /exit        退出（空输入 Ctrl-D 也可退出）",
		"按键：",
		"  Enter 发送；Shift+Enter / Ctrl+J / Alt+Enter 换行；支持多行粘贴进输入框",
		"  ↑/↓ 在首行/末行翻阅输入历史；用终端滚动条查看上方完整对话记录",
		"  Ctrl-C 运行中停止本轮并清空排队，空闲退出；Esc 运行中停止本轮",
	}, "\n")
}

func (m *tuiModel) pickAgentArg(arg string) tea.Cmd {
	id := arg
	if n, err := strconv.Atoi(arg); err == nil {
		if n < 1 || n > len(m.agents) {
			return m.emitCmd([]string{m.formatNotice("warn", fmt.Sprintf("编号超出范围：%d", n))})
		}
		id = m.agents[n-1].ID
	}
	for _, a := range m.agents {
		if a.ID == id {
			return m.switchAgent(a.ID, a.Name)
		}
	}
	return m.emitCmd([]string{m.formatNotice("warn", "找不到 agent："+arg)})
}

func (m *tuiModel) switchAgent(id, name string) tea.Cmd {
	m.abandonLocalStream()
	m.agentID, m.agentName = id, name
	m.sessionID = ""
	m.sessionStatus = ""
	m.effectiveModel = ""
	m.histIdx = len(m.history)
	saveSelection(Selection{AgentID: id})
	return m.emitCmd([]string{m.formatNotice("info", "已切换到 "+name+"（新会话）")})
}

func (m *tuiModel) selectSession(sid string) tea.Cmd {
	if sid == "" {
		return nil
	}
	m.abandonLocalStream()
	m.sessionID = sid
	m.sessionStatus = ""
	m.effectiveModel = ""
	saveSelection(Selection{AgentID: m.agentID, SessionID: sid})
	return m.emitCmd([]string{m.formatNotice("info", "续聊会话 "+sid+"（发送消息即继续该会话）")})
}

func (m *tuiModel) handleSessionsLoaded(msg sessionsLoadedMsg) tea.Cmd {
	if msg.err != nil {
		return m.emitCmd(m.errorBlocks(msg.err))
	}
	sessions := msg.sessions
	if msg.arg != "" {
		sid, err := resolveSessionArg(sessions, msg.arg)
		if err != nil {
			return m.emitCmd([]string{m.formatNotice("warn", err.Error())})
		}
		return m.selectSession(sid)
	}
	if len(sessions) == 0 {
		return m.emitCmd([]string{m.formatNotice("info", "还没有会话")})
	}
	if m.plain || m.pipeIn {
		return m.emitCmd([]string{sessionListText(sessions)})
	}
	items := make([]pickerItem, 0, len(sessions))
	for _, s := range sessions {
		title := s.Title
		if title == "" {
			title = "（无标题）"
		}
		items = append(items, pickerItem{
			id:     s.ID,
			title:  title,
			desc:   shortID(s.ID),
			active: s.ID == m.sessionID,
		})
	}
	m.openPicker("session", "选择要续聊的会话", items)
	return nil
}

func agentListText(agents []Agent, activeID string) string {
	lines := make([]string, 0, len(agents)+1)
	for i, a := range agents {
		mark := " "
		if a.ID == activeID {
			mark = "*"
		}
		lines = append(lines, fmt.Sprintf("%s %d. %s (%s)", mark, i+1, a.Name, a.ID))
	}
	lines = append(lines, "用 /agents <编号|id> 切换")
	return strings.Join(lines, "\n")
}

func sessionListText(sessions []Session) string {
	lines := make([]string, 0, len(sessions)+1)
	for i, s := range sessions {
		title := s.Title
		if title == "" {
			title = "（无标题）"
		}
		lines = append(lines, fmt.Sprintf("%d. %s (%s)", i+1, title, s.ID))
	}
	lines = append(lines, "用 /sessions <编号|id> 续聊")
	return strings.Join(lines, "\n")
}

func resolveSessionArg(sessions []Session, arg string) (string, error) {
	if n, err := strconv.Atoi(arg); err == nil {
		if n < 1 || n > len(sessions) {
			return "", fmt.Errorf("编号超出范围：%d", n)
		}
		return sessions[n-1].ID, nil
	}
	if strings.TrimSpace(arg) == "" {
		return "", errors.New("会话 id 不能为空")
	}
	return arg, nil
}

// ---- 选择器（/agents、/sessions） ----

func (m *tuiModel) openAgentPicker() {
	items := make([]pickerItem, 0, len(m.agents))
	for _, a := range m.agents {
		desc := a.Model
		if desc == "" {
			desc = shortID(a.ID)
		}
		items = append(items, pickerItem{id: a.ID, title: a.Name, desc: desc, active: a.ID == m.agentID})
	}
	m.openPicker("agent", "选择 Agent", items)
}

func (m *tuiModel) openPicker(kind, title string, items []pickerItem) {
	m.pickerOpen = true
	m.pickerKind = kind
	m.pickerTitle = title
	m.pickerItems = items
	m.pickerCursor = 0
	m.pickerOffset = 0
	m.pickerInput.SetValue("")
	m.pickerInput.SetWidth(max(4, m.width-pickerLabelWidth()))
	m.input.Blur()
	_ = m.pickerInput.Focus()
}

func (m *tuiModel) closePicker() {
	m.pickerOpen = false
	m.pickerItems = nil
	m.pickerCursor = 0
	m.pickerOffset = 0
	m.pickerInput.Blur()
	_ = m.input.Focus()
}

func (m *tuiModel) pastePicker(msg tea.PasteMsg) tea.Cmd {
	before := m.pickerInput.Value()
	m.pickerInput, _ = m.pickerInput.Update(msg)
	if m.pickerInput.Value() != before {
		m.pickerCursor, m.pickerOffset = 0, 0
	}
	m.clampPicker(len(m.filteredPickerItems()))
	return nil
}

func (m *tuiModel) filteredPickerItems() []pickerItem {
	q := strings.ToLower(strings.TrimSpace(m.pickerInput.Value()))
	if q == "" {
		return m.pickerItems
	}
	out := make([]pickerItem, 0, len(m.pickerItems))
	for _, it := range m.pickerItems {
		if strings.Contains(strings.ToLower(it.title), q) ||
			strings.Contains(strings.ToLower(it.id), q) ||
			strings.Contains(strings.ToLower(it.desc), q) {
			out = append(out, it)
		}
	}
	return out
}

func (m *tuiModel) clampPicker(n int) {
	if n <= 0 {
		m.pickerCursor = 0
		m.pickerOffset = 0
		return
	}
	m.pickerCursor = max(0, min(m.pickerCursor, n-1))
	if m.pickerCursor < m.pickerOffset {
		m.pickerOffset = m.pickerCursor
	}
	if m.pickerCursor >= m.pickerOffset+maxPickerRows {
		m.pickerOffset = m.pickerCursor - maxPickerRows + 1
	}
	m.pickerOffset = max(0, m.pickerOffset)
}

func (m tuiModel) handlePickerKey(k tea.KeyPressMsg) (tuiModel, tea.Cmd) {
	items := m.filteredPickerItems()
	switch k.String() {
	case "esc", "ctrl+c":
		m.closePicker()
		return m, nil

	case "up":
		if m.pickerCursor > 0 {
			m.pickerCursor--
			m.clampPicker(len(items))
		}
		return m, nil

	case "down":
		if m.pickerCursor < len(items)-1 {
			m.pickerCursor++
			m.clampPicker(len(items))
		}
		return m, nil

	case "enter":
		if len(items) == 0 {
			return m, nil
		}
		chosen := items[min(m.pickerCursor, len(items)-1)]
		kind := m.pickerKind
		m.closePicker()
		if kind == "agent" {
			return m, m.switchAgent(chosen.id, chosen.title)
		}
		return m, m.selectSession(chosen.id)
	}

	before := m.pickerInput.Value()
	var cmd tea.Cmd
	m.pickerInput, cmd = m.pickerInput.Update(k)
	if m.pickerInput.Value() != before {
		m.pickerCursor, m.pickerOffset = 0, 0
	}
	m.clampPicker(len(m.filteredPickerItems()))
	return m, cmd
}
