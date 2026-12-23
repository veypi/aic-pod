package interact

import (
	"strings"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/styles"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	accentColor = lipgloss.Color("36")  // cyan
	okColor     = lipgloss.Color("42")  // green
	dimColor    = lipgloss.Color("245") // soft gray
	faintColor  = lipgloss.Color("240") // faint gray
	warnColor   = lipgloss.Color("214") // amber
	errColor    = lipgloss.Color("203") // soft red
)

func newMarkdownRenderer(width int, plain bool) *glamour.TermRenderer {
	style := styles.DarkStyle
	if plain {
		style = styles.NoTTYStyle
	}
	w := max(20, width-2)
	r, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(style),
		glamour.WithWordWrap(w),
		glamour.WithPreservedNewLines(),
	)
	if err != nil {
		return nil
	}
	return r
}

func (m *tuiModel) renderMarkdown(text string) string {
	text = strings.Trim(text, "\r\n")
	if strings.TrimSpace(text) == "" {
		return ""
	}
	w := m.wrapWidth()
	if m.md == nil || m.mdWidth != w {
		m.md = newMarkdownRenderer(w, m.plain)
		m.mdWidth = w
	}
	if m.md != nil {
		if out, err := m.md.Render(text); err == nil {
			return strings.Trim(out, "\r\n")
		}
	}
	// Markdown 渲染失败不应丢正文：退回原文。
	return text
}

func (m *tuiModel) wrapWidth() int {
	return max(20, m.width-2)
}

func (m *tuiModel) formatUserBlock(text string) string {
	if m.plain {
		return "你：\n" + text
	}
	dimBar := lipgloss.NewStyle().Foreground(faintColor).Render("▌ ")
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines)+1)
	out = append(out, lipgloss.NewStyle().Foreground(accentColor).Bold(true).Render("你"))
	for _, ln := range lines {
		out = append(out, dimBar+ln)
	}
	return strings.Join(out, "\n")
}

func (m *tuiModel) formatReasoningBlock(reason string) string {
	reason = strings.Trim(reason, "\r\n")
	if strings.TrimSpace(reason) == "" {
		return ""
	}
	if m.plain {
		return "思考过程：\n" + reason
	}
	head := lipgloss.NewStyle().Foreground(dimColor).Bold(true).Render("思考过程")
	dim := lipgloss.NewStyle().Foreground(dimColor).Italic(true)
	lines := strings.Split(reason, "\n")
	out := make([]string, 0, len(lines)+1)
	out = append(out, head)
	for _, ln := range lines {
		out = append(out, dim.Render("│ "+ln))
	}
	return strings.Join(out, "\n")
}

func (m *tuiModel) formatAssistantBlock() string {
	parts := make([]string, 0, 2)
	if r := m.formatReasoningBlock(string(m.curReason)); r != "" {
		parts = append(parts, r)
	}
	if s := m.renderMarkdown(string(m.curText)); s != "" {
		parts = append(parts, s)
	}
	return strings.Join(parts, "\n\n")
}

func (m *tuiModel) formatNotice(kind, text string) string {
	text = strings.TrimRight(text, "\r\n")
	if text == "" {
		return ""
	}
	if m.plain {
		switch kind {
		case "err":
			return "错误：" + text
		case "warn":
			return "提示：" + text
		default:
			return text
		}
	}
	var st lipgloss.Style
	switch kind {
	case "err":
		st = lipgloss.NewStyle().Foreground(errColor)
		return st.Render("✗ " + text)
	case "warn":
		st = lipgloss.NewStyle().Foreground(warnColor)
		return st.Render("! " + text)
	default:
		st = lipgloss.NewStyle().Foreground(dimColor)
		return st.Render(text)
	}
}

func compactPreview(s string, maxWidth int) string {
	s = strings.Join(strings.Fields(s), " ")
	return ansi.Truncate(s, maxWidth, "…")
}

func shortID(id string) string {
	if id == "" {
		return "新会话"
	}
	r := []rune(id)
	if len(r) <= 10 {
		return id
	}
	return string(r[:8]) + "…"
}
