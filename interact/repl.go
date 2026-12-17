package interact

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
)

// Options 是 REPL 的运行参数（Stdin/Stdout/Stderr/Signals 可注入，便于测试）。
type Options struct {
	AgentID string // -agent 覆盖并更新记忆
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Signals <-chan os.Signal // 默认 os.Interrupt（Ctrl-C）
}

// Run 运行终端 REPL，直到 /quit、EOF 或非运行状态 Ctrl-C。
func Run(ctx context.Context, c *Client, o Options) error {
	if o.Stdin == nil {
		o.Stdin = os.Stdin
	}
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	r := &repl{
		c: c, in: bufio.NewReader(o.Stdin), out: o.Stdout, errOut: o.Stderr,
		quit: make(chan struct{}), sig: o.Signals,
	}
	if r.sig == nil {
		ch := make(chan os.Signal, 2)
		signal.Notify(ch, os.Interrupt)
		defer signal.Stop(ch)
		r.sig = ch
	}

	agents, err := c.ListAgents(ctx)
	if err != nil {
		return err
	}
	if len(agents) == 0 {
		return errors.New("没有可用 agent（请先在平台创建）")
	}
	r.agents = agents
	sel := loadSelection()
	r.sessionID = sel.SessionID
	switch {
	case o.AgentID != "":
		r.agentID = o.AgentID
	case sel.AgentID != "":
		r.agentID = sel.AgentID
	default:
		r.agentID = agents[0].ID
	}
	r.resolveAgent()
	fmt.Fprintf(r.out, "aic agent —— %s\n", r.agentName)
	fmt.Fprintln(r.out, "命令：/new 新会话 · /agents [编号|id] 切换 · /sessions [编号|id] 续聊 · /model <模型> · /quit 退出")
	if r.sessionID != "" {
		fmt.Fprintf(r.out, "续聊会话 %s（/new 开新会话）\n", r.sessionID)
	}
	r.lines = make(chan string)
	go r.readLines()
	defer r.closeQuit()
	return r.loop(ctx)
}

type repl struct {
	c      *Client
	in     *bufio.Reader
	out    io.Writer
	errOut io.Writer

	lines  chan string
	events <-chan Event
	cancel context.CancelFunc
	quit   chan struct{}
	quitMu sync.Once
	sig    <-chan os.Signal

	agents    []Agent
	agentID   string
	agentName string
	sessionID string
	model     string
	pending   string
	eof       bool
}

func (r *repl) closeQuit() {
	r.quitMu.Do(func() { close(r.quit) })
}

// resolveAgent 把 agentID 落到列表里的真实条目；不存在则回落第一个并提示。
func (r *repl) resolveAgent() {
	for _, a := range r.agents {
		if a.ID == r.agentID {
			r.agentName = a.Name
			return
		}
	}
	if r.agentID != "" {
		fmt.Fprintf(r.out, "（agent %s 不存在或不可用，已回落到 %s）\n", r.agentID, r.agents[0].Name)
	}
	r.agentID = r.agents[0].ID
	r.agentName = r.agents[0].Name
}

func (r *repl) readLines() {
	for {
		line, err := r.in.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line != "" {
			select {
			case r.lines <- line:
			case <-r.quit:
				return
			}
		}
		if err != nil {
			close(r.lines) // EOF
			return
		}
	}
}

// loop 统一事件循环：用户输入 / SSE 事件 / Ctrl-C。events 为 nil 时该分支永远阻塞。
func (r *repl) loop(ctx context.Context) error {
	for {
		// EOF（stdin 关闭）且有活动流：等流结束再退出，避免截断输出。
		if r.eof && r.events == nil {
			return nil
		}
		select {
		case <-r.quit:
			return nil
		case line, ok := <-r.lines:
			if !ok {
				r.eof = true
				r.lines = nil // 关闭该分支
				continue
			}
			r.handleLine(ctx, line)
		case ev, ok := <-r.events:
			if !ok {
				r.finishStream(ctx)
				continue
			}
			r.renderEvent(ev)
		case <-r.sig:
			r.interrupt()
		}
	}
}

func (r *repl) handleLine(ctx context.Context, line string) {
	if strings.HasPrefix(line, "/") {
		r.handleCommand(ctx, line)
		return
	}
	if r.events != nil {
		// 流式期间的输入排队，本轮结束后提交（不打断正在生成的内容）。
		r.pending = line
		fmt.Fprintln(r.out, "（已排队，本轮结束后提交；Ctrl-C 停止本轮）")
		return
	}
	r.submit(ctx, line)
}

func (r *repl) submit(ctx context.Context, text string) {
	sctx, cancel := context.WithCancel(ctx)
	events, err := r.c.SubmitStream(sctx, SubmitRequest{
		AgentID: r.agentID, SessionID: r.sessionID, Model: r.model,
		Input: []InputItem{{Type: "text", Text: text}},
	})
	if err != nil {
		cancel()
		r.reportError(err)
		return
	}
	r.cancel = cancel
	r.events = events
}

func (r *repl) renderEvent(ev Event) {
	switch ev.Name {
	case "session.accepted":
		var payload struct {
			Accepted struct {
				SessionID string `json:"session_id"`
			} `json:"accepted"`
		}
		if json.Unmarshal(ev.Data, &payload) == nil && payload.Accepted.SessionID != "" {
			r.sessionID = payload.Accepted.SessionID
		}
	case "MESSAGE_DELTA":
		var payload struct {
			Kind  string `json:"kind"`
			Delta string `json:"delta"`
		}
		if json.Unmarshal(ev.Data, &payload) == nil && (payload.Kind == "" || payload.Kind == "text") {
			fmt.Fprint(r.out, payload.Delta)
		}
	case "SESSION_STATE":
		var payload struct {
			Status    string `json:"status"`
			LastError string `json:"last_error"`
		}
		if json.Unmarshal(ev.Data, &payload) == nil && payload.LastError != "" {
			fmt.Fprintf(r.errOut, "\n错误：%s\n", payload.LastError)
		}
	case "MESSAGE_RETRY":
		fmt.Fprint(r.out, "\n（重试中）")
	default:
		// 未知事件静默忽略（前向兼容）。
	}
}

func (r *repl) finishStream(ctx context.Context) {
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.events = nil
	fmt.Fprintln(r.out)
	saveSelection(Selection{AgentID: r.agentID, SessionID: r.sessionID})
	if r.pending != "" {
		text := r.pending
		r.pending = ""
		r.submit(ctx, text)
	}
}

// interrupt Ctrl-C：运行中 → /stop + 断流；非运行状态 → 退出。
func (r *repl) interrupt() {
	if r.events != nil {
		if r.sessionID != "" {
			_ = r.c.StopSession(context.Background(), r.sessionID)
		}
		if r.cancel != nil {
			r.cancel()
			r.cancel = nil
		}
		r.events = nil
		r.pending = ""
		fmt.Fprintln(r.out, "\n已停止")
		return
	}
	r.closeQuit()
}

func (r *repl) reportError(err error) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		fmt.Fprintf(r.errOut, "错误：%s\n", apiErr.Error())
		if hint := apiErr.Hint(); hint != "" {
			fmt.Fprintln(r.errOut, hint)
		}
		return
	}
	fmt.Fprintf(r.errOut, "错误：%v\n", err)
}

func (r *repl) handleCommand(ctx context.Context, line string) {
	fields := strings.Fields(line)
	switch fields[0] {
	case "/quit", "/exit":
		r.closeQuit()
	case "/new":
		r.sessionID = ""
		fmt.Fprintln(r.out, "已开新会话")
	case "/model":
		if len(fields) < 2 {
			fmt.Fprintln(r.out, "用法：/model <模型名>")
			return
		}
		r.model = fields[1]
		fmt.Fprintf(r.out, "模型已设为 %s\n", r.model)
	case "/agents":
		if len(fields) < 2 {
			r.listAgents()
			return
		}
		r.pickAgent(fields[1])
	case "/sessions":
		if len(fields) < 2 {
			r.listSessions(ctx)
			return
		}
		r.pickSession(ctx, fields[1])
	default:
		fmt.Fprintf(r.out, "未知命令 %s\n", fields[0])
	}
}

func (r *repl) listAgents() {
	for i, a := range r.agents {
		mark := " "
		if a.ID == r.agentID {
			mark = "*"
		}
		fmt.Fprintf(r.out, "%s %d. %s (%s)\n", mark, i+1, a.Name, a.ID)
	}
	fmt.Fprintln(r.out, "用 /agents <编号|id> 切换")
}

func (r *repl) pickAgent(arg string) {
	id := arg
	if n, err := strconv.Atoi(arg); err == nil {
		if n < 1 || n > len(r.agents) {
			fmt.Fprintf(r.out, "编号超出范围：%d\n", n)
			return
		}
		id = r.agents[n-1].ID
	}
	for _, a := range r.agents {
		if a.ID == id {
			r.agentID, r.agentName = a.ID, a.Name
			r.sessionID = "" // 换 agent 开新会话
			saveSelection(Selection{AgentID: r.agentID})
			fmt.Fprintf(r.out, "已切换到 %s（新会话）\n", a.Name)
			return
		}
	}
	fmt.Fprintf(r.out, "找不到 agent：%s\n", arg)
}

func (r *repl) listSessions(ctx context.Context) {
	sessions, err := r.c.ListSessions(ctx)
	if err != nil {
		r.reportError(err)
		return
	}
	if len(sessions) == 0 {
		fmt.Fprintln(r.out, "还没有会话")
		return
	}
	for i, s := range sessions {
		title := s.Title
		if title == "" {
			title = "（无标题）"
		}
		fmt.Fprintf(r.out, "%d. %s (%s)\n", i+1, title, s.ID)
	}
	fmt.Fprintln(r.out, "用 /sessions <编号|id> 续聊")
}

func (r *repl) pickSession(ctx context.Context, arg string) {
	if n, err := strconv.Atoi(arg); err == nil {
		sessions, err := r.c.ListSessions(ctx)
		if err != nil {
			r.reportError(err)
			return
		}
		if n < 1 || n > len(sessions) {
			fmt.Fprintf(r.out, "编号超出范围：%d\n", n)
			return
		}
		r.sessionID = sessions[n-1].ID
	} else {
		r.sessionID = arg
	}
	saveSelection(Selection{AgentID: r.agentID, SessionID: r.sessionID})
	fmt.Fprintf(r.out, "续聊会话 %s\n", r.sessionID)
}
