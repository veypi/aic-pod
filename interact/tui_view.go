package interact

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const pickerFilterLabel = "过滤: "

func ansiWidth(s string) int { return ansi.StringWidth(s) }

func pickerLabelWidth() int { return ansi.StringWidth(pickerFilterLabel) }

func (m tuiModel) displayModel() string {
	if m.modelOverride != "" {
		return m.modelOverride
	}
	if m.effectiveModel != "" {
		return m.effectiveModel
	}
	for _, a := range m.agents {
		if a.ID == m.agentID {
			if a.Model != "" {
				return a.Model
			}
			break
		}
	}
	return "默认模型"
}

func (m tuiModel) slashHint() string {
	v := m.input.Value()
	if !strings.HasPrefix(v, "/") || strings.ContainsAny(v, " \t\n") {
		return ""
	}
	commands := [][2]string{
		{"/new", "新会话"},
		{"/agents", "切换 Agent"},
		{"/sessions", "续聊会话"},
		{"/model", "设置模型"},
		{"/help", "帮助"},
		{"/quit", "退出"},
	}
	var parts []string
	for _, c := range commands {
		if strings.HasPrefix(c[0], v) {
			parts = append(parts, c[0]+" "+c[1])
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "   ")
}

func (m tuiModel) statusBar() string {
	w := max(1, m.width)
	sessionLabel := "新会话"
	if m.sessionID != "" {
		sessionLabel = shortID(m.sessionID)
	}
	dim := lipgloss.NewStyle().Foreground(dimColor)
	left := lipgloss.NewStyle().Foreground(accentColor).Bold(true).Render(m.agentName) +
		dim.Render(" · "+m.displayModel()+" · "+sessionLabel)

	var right string
	switch {
	case m.loadingSessions && !m.running:
		right = m.spinner.View() + dim.Render(" 加载会话…")
	case m.running:
		text := "生成中"
		if m.retryNote != "" {
			text = m.retryNote
		}
		right = m.spinner.View() + dim.Render(" "+text)
		if len(m.queue) > 0 {
			right += dim.Render(fmt.Sprintf(" · 排队 %d", len(m.queue)))
		}
	case m.sessionStatus == "waiting":
		right = lipgloss.NewStyle().Foreground(warnColor).Render("! 等待审批/输入")
	default:
		right = dim.Render("就绪")
	}
	if m.totalTokens > 0 {
		right += dim.Render(" · " + strconv.FormatInt(m.totalTokens, 10) + " tok")
	}

	// 严格限制总宽度 ≤ w，保证 inline 视图每行不折行，硬件光标行号准确。
	rightW := min(ansi.StringWidth(right), max(0, w/2))
	right = ansi.Truncate(right, rightW, "")
	rightW = ansi.StringWidth(right)
	leftW := max(0, w-rightW-1)
	left = ansi.Truncate(left, leftW, "")
	gap := max(0, w-ansi.StringWidth(left)-rightW)
	out := left + strings.Repeat(" ", gap) + right
	return ansi.Truncate(out, w, "")
}

func (m tuiModel) helpLine() string {
	var s string
	switch {
	case m.pickerOpen:
		s = "↑↓ 选择 · Enter 确认 · Esc 取消 · 输入文字过滤"
	case m.running:
		s = "Esc / Ctrl-C 停止本轮 · 输入后回车可加入排队"
	default:
		s = "Enter 发送 · Shift+Enter/Ctrl+J 换行 · / 命令 · ↑↓ 历史"
	}
	return lipgloss.NewStyle().Foreground(faintColor).Render(s)
}

// pickerViewLines 返回选择器面板的每一行（过滤输入框单独占一行，便于精确计算光标行号）。
func (m tuiModel) pickerViewLines(w int) (lines []string, filterLineIdx int, labelWidth int) {
	items := m.filteredPickerItems()
	cursor := min(m.pickerCursor, max(0, len(items)-1))
	offset := m.pickerOffset
	if offset >= len(items) {
		offset = max(0, len(items)-maxPickerRows)
	}
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+maxPickerRows {
		offset = max(0, cursor-maxPickerRows+1)
	}

	title := lipgloss.NewStyle().Foreground(accentColor).Bold(true).Render(m.pickerTitle) +
		lipgloss.NewStyle().Foreground(faintColor).Render(fmt.Sprintf("（%d/%d 项）", len(items), len(m.pickerItems)))
	lines = append(lines, ansi.Truncate(title, max(1, w), ""))
	for i := offset; i < len(items) && i < offset+maxPickerRows; i++ {
		it := items[i]
		mark := "  "
		if i == cursor {
			mark = "> "
		}
		text := it.title
		if it.active {
			text += " [当前]"
		}
		if it.desc != "" {
			text += "  " + it.desc
		}
		text = ansi.Truncate(text, max(1, w-4), "…")
		row := mark + text
		if i == cursor {
			row = lipgloss.NewStyle().Foreground(accentColor).Bold(true).Render(mark + text)
		}
		lines = append(lines, ansi.Truncate(row, max(1, w), ""))
	}
	if len(items) == 0 {
		lines = append(lines, lipgloss.NewStyle().Foreground(faintColor).Render("  无匹配项"))
	}

	labelWidth = pickerLabelWidth()
	filterLineIdx = len(lines)
	lines = append(lines, ansi.Truncate(pickerFilterLabel+m.pickerInput.View(), max(1, w), ""))
	return lines, filterLineIdx, labelWidth
}

func (m tuiModel) View() tea.View {
	if m.plain {
		return tea.NewView("")
	}
	w := max(1, m.width)
	termH := max(4, m.height)

	inputView := m.input.View()
	inputH := strings.Count(inputView, "\n") + 1

	var pickerLines []string
	pickerFilterIdx, pickerLabelW := 0, 0
	if m.pickerOpen {
		pickerLines, pickerFilterIdx, pickerLabelW = m.pickerViewLines(w)
	}
	pickerH := len(pickerLines)

	hint := ""
	hintH := 0
	if !m.pickerOpen {
		if h := m.slashHint(); h != "" {
			hint = ansi.Truncate(lipgloss.NewStyle().Foreground(faintColor).Render(h), w, "")
			hintH = 1
		}
	}

	bottomPart := inputView
	bottomLines := inputH
	if m.pickerOpen {
		bottomPart = strings.Join(pickerLines, "\n")
		bottomLines = pickerH
	}

	// 底部固定行数 = 分隔线(1) + 输入框/选择器 + 命令提示 + 状态栏(1) + 帮助行(1)。
	bottomH := 3 + bottomLines + hintH
	maxLive := max(0, termH-bottomH)
	var livePart string
	if m.liveRendered != "" && maxLive > 0 {
		lines := strings.Split(m.liveRendered, "\n")
		if len(lines) > maxLive {
			if maxLive >= 2 {
				lines = lines[len(lines)-(maxLive-1):]
				head := ansi.Truncate(lipgloss.NewStyle().Foreground(faintColor).Render("…（实时预览仅显示末尾，完成后保留完整记录）"), w, "")
				lines = append([]string{head}, lines...)
			} else {
				lines = lines[len(lines)-maxLive:]
			}
		}
		for i, ln := range lines {
			lines[i] = ansi.Truncate(ln, w, "")
		}
		livePart = strings.Join(lines, "\n")
	}

	var parts []string
	rowsSoFar := 0
	appendPart := func(s string) int {
		if s == "" {
			return rowsSoFar
		}
		base := rowsSoFar
		parts = append(parts, s)
		rowsSoFar += strings.Count(s, "\n") + 1
		return base
	}

	if livePart != "" {
		appendPart(livePart)
	}
	appendPart(ansi.Truncate(lipgloss.NewStyle().Foreground(faintColor).Render(strings.Repeat("─", w)), w, ""))

	var cursor *tea.Cursor
	if m.pickerOpen {
		baseY := appendPart(bottomPart)
		if c := m.pickerInput.Cursor(); c != nil {
			cp := *c
			cp.Position.Y += baseY + pickerFilterIdx
			cp.Position.X += pickerLabelW
			cp.Blink = false
			cursor = &cp
		}
	} else {
		if hint != "" {
			appendPart(hint)
		}
		baseY := appendPart(bottomPart)
		if c := m.input.Cursor(); c != nil {
			cp := *c
			cp.Position.Y += baseY
			cp.Blink = false
			cursor = &cp
		}
	}

	appendPart(ansi.Truncate(m.statusBar(), w, ""))
	appendPart(ansi.Truncate(m.helpLine(), w, ""))

	v := tea.NewView(strings.Join(parts, "\n"))
	v.AltScreen = false
	v.WindowTitle = "aic agent - " + m.agentName
	if cursor != nil {
		if cursor.Position.Y < 0 {
			cursor.Position.Y = 0
		}
		v.Cursor = cursor
	}
	return v
}
