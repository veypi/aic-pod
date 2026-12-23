package interact

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"golang.org/x/term"
)

// Options 是终端交互层的运行参数（Stdin/Stdout/Stderr/Signals 可注入，便于测试）。
type Options struct {
	AgentID string // -agent 覆盖并更新记忆
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Signals <-chan os.Signal // 默认监听 os.Interrupt 与 SIGTERM
}

// Run 运行内联式终端 Agent 界面（Bubble Tea inline TUI），直到 /quit、
// 管道输入 EOF 后队列清空、空闲 Ctrl-C 或父 context 取消。
func Run(ctx context.Context, c *Client, o Options) error {
	return runTUI(ctx, c, o, nil)
}

func runTUI(ctx context.Context, c *Client, o Options, extra []tea.ProgramOption) error {
	if o.Stdin == nil {
		o.Stdin = os.Stdin
	}
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}

	agents, err := c.ListAgents(ctx)
	if err != nil {
		return err
	}
	if len(agents) == 0 {
		return errors.New("没有可用 agent（请先在平台创建）")
	}

	sel := loadSelection()
	wantAgent := sel.AgentID
	if o.AgentID != "" {
		wantAgent = o.AgentID
	}
	if wantAgent == "" {
		wantAgent = agents[0].ID
	}
	agentID, agentName := "", ""
	for _, a := range agents {
		if a.ID == wantAgent {
			agentID, agentName = a.ID, a.Name
			break
		}
	}
	fallbackNote := ""
	if agentID == "" {
		agentID, agentName = agents[0].ID, agents[0].Name
		fallbackNote = fmt.Sprintf("agent %s 不存在或不可用，已回落到 %s", wantAgent, agentName)
	}
	sessionID := ""
	if sel.SessionID != "" && agentID == sel.AgentID {
		sessionID = sel.SessionID
	}

	stdinTTY := isTerminalReader(o.Stdin)
	stdoutTTY := isTerminalWriter(o.Stdout)
	plain := !stdoutTTY

	banner := buildBanner(plain, agentName, sessionID, fallbackNote)
	if _, err := io.WriteString(o.Stdout, banner+"\n\n"); err != nil {
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	sigCh := o.Signals
	if sigCh == nil {
		ch := make(chan os.Signal, 4)
		signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(ch)
		sigCh = ch
	}

	m := newTUIModel(modelInit{
		ctx:        runCtx,
		client:     c,
		agents:     agents,
		agentID:    agentID,
		agentName:  agentName,
		sessionID:  sessionID,
		plain:      plain,
		pipeIn:     !stdinTTY,
		pipeReader: bufio.NewReader(o.Stdin),
		out:        &syncWriter{mu: &sync.Mutex{}, w: o.Stdout},
	})

	progOpts := []tea.ProgramOption{
		tea.WithContext(runCtx),
		tea.WithOutput(o.Stdout),
		tea.WithoutSignalHandler(),
	}
	if !stdinTTY {
		progOpts = append(progOpts, tea.WithInput(nil))
	} else {
		progOpts = append(progOpts, tea.WithInput(o.Stdin))
	}
	if plain {
		progOpts = append(progOpts, tea.WithoutRenderer())
	}
	progOpts = append(progOpts, extra...)

	p := tea.NewProgram(m, progOpts...)
	go func() {
		for {
			select {
			case <-runCtx.Done():
				return
			case s, ok := <-sigCh:
				if !ok {
					return
				}
				p.Send(signalMsg{sig: s})
			}
		}
	}()

	_, err = p.Run()
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, tea.ErrProgramKilled) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	if errors.Is(err, tea.ErrInterrupted) {
		return nil
	}
	return err
}

func isTerminalReader(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func isTerminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd())) && os.Getenv("TERM") != "dumb"
}

func buildBanner(plain bool, agentName, sessionID, fallbackNote string) string {
	lines := []string{}
	if plain {
		lines = append(lines, "aic agent —— "+agentName)
		lines = append(lines, "Enter 发送 · Shift+Enter/Ctrl+J 换行 · /help 查看命令 · /quit 退出")
	} else {
		title := lipgloss.NewStyle().Foreground(accentColor).Bold(true).Render("aic agent")
		lines = append(lines, title+" —— "+lipgloss.NewStyle().Bold(true).Render(agentName))
		lines = append(lines, lipgloss.NewStyle().Foreground(dimColor).Render("Enter 发送 · Shift+Enter/Ctrl+J 换行 · ↑↓ 历史 · /help 命令 · Ctrl-C 停止/退出"))
	}
	if sessionID != "" {
		lines = append(lines, fmt.Sprintf("续聊会话 %s（/new 开新会话）", sessionID))
	}
	if fallbackNote != "" {
		lines = append(lines, "（"+fallbackNote+"）")
	}
	return strings.Join(lines, "\n")
}

type syncWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}
