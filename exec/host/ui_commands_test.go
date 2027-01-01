package host

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/vsh/commands"
)

func TestUITabsAndScriptCommands(t *testing.T) {
	var got []UICommandRequest
	c := &Client{uiHandler: func(ctx context.Context, req UICommandRequest) (string, error) {
		got = append(got, req)
		if req.Op == UIOpTabs {
			return `[{"tab_id":1,"active":true}]`, nil
		}
		return "script-ok", nil
	}}

	var out bytes.Buffer
	if err := c.runTabsCommand(context.Background(), &commands.Invocation{Args: nil, Stdout: &out}); err != nil {
		t.Fatalf("tabs failed: %v", err)
	}
	if strings.TrimSpace(out.String()) != `[{"tab_id":1,"active":true}]` {
		t.Fatalf("unexpected tabs output: %q", out.String())
	}

	out.Reset()
	err := c.runUICommand(context.Background(), &commands.Invocation{
		Args:   []string{"--tab_id", "2", "--script", `return await open({url:"/a"})`},
		Stdout: &out,
	})
	if err != nil || strings.TrimSpace(out.String()) != "script-ok" {
		t.Fatalf("ui --script failed: out=%q err=%v", out.String(), err)
	}

	// stdin 管道传脚本（--script -），无需 shell 转义嵌套引号
	out.Reset()
	err = c.runUICommand(context.Background(), &commands.Invocation{
		Args:   []string{"--script", "-"},
		Stdin:  strings.NewReader(`return await win("w1").send({text:"你好"})`),
		Stdout: &out,
	})
	if err != nil {
		t.Fatalf("ui --script - failed: %v", err)
	}

	// --input JSON 传参
	out.Reset()
	if err := c.runUICommand(context.Background(), &commands.Invocation{
		Args:   []string{"--input", `{"tab_id":3,"script":"return 7"}`},
		Stdout: &out,
	}); err != nil {
		t.Fatalf("ui --input failed: %v", err)
	}

	// tabs --tab_id N 只查指定 tab 窗口
	out.Reset()
	if err := c.runTabsCommand(context.Background(), &commands.Invocation{Args: []string{"--tab_id", "2"}, Stdout: &out}); err != nil {
		t.Fatalf("tabs --tab_id failed: %v", err)
	}
	if got[len(got)-1].Op != UIOpTabs || got[len(got)-1].TabID != 2 {
		t.Fatalf("expected UIOpTabs TabID=2, got %+v", got[len(got)-1])
	}
	got = got[:len(got)-1]

	if len(got) != 4 {
		t.Fatalf("expected 4 handler calls, got %d", len(got))
	}
	if got[0].Op != UIOpTabs {
		t.Fatalf("first call should be tabs: %+v", got[0])
	}
	if got[1].TabID != 2 || got[1].Script != `return await open({url:"/a"})` {
		t.Fatalf("unexpected req[1]: %+v", got[1])
	}
	if got[2].TabID != 0 || got[2].Script != `return await win("w1").send({text:"你好"})` {
		t.Fatalf("unexpected req[2]: %+v", got[2])
	}
	if got[3].TabID != 3 || got[3].Script != "return 7" {
		t.Fatalf("unexpected req[3]: %+v", got[3])
	}
}

func TestUICommandCarriesExecIdentityFromContext(t *testing.T) {
	saved := cfg.Global
	cfg.Global = cfg.NewOptions()
	t.Cleanup(func() { cfg.Global = saved })
	c, _ := testClient(t)
	var got UICommandRequest
	c.uiHandler = func(ctx context.Context, req UICommandRequest) (string, error) {
		got = req
		return "ok", nil
	}
	caller := testCaller()
	caller.AgentID = "agent_ui_1"
	r := callTool(t, c, context.Background(), caller, execRequest("ui --script 'return 1'", 10000))
	if r.Error != nil {
		t.Fatalf("ui exec failed: %+v", r.Error)
	}
	if got.UserID != "owner" || got.SessionID != "s1" || got.AgentID != "agent_ui_1" {
		t.Fatalf("UICommandRequest identity = %+v, want owner/s1/agent_ui_1", got)
	}
}

func TestUICommandErrorsWithoutBridgeOrBadArgs(t *testing.T) {
	empty := &Client{}
	if err := empty.runUICommand(context.Background(), &commands.Invocation{Args: []string{"--script", "return 1"}}); err == nil {
		t.Fatal("expected error when UI bridge missing")
	}
	c := &Client{uiHandler: func(ctx context.Context, req UICommandRequest) (string, error) { return "", nil }}
	for _, args := range [][]string{nil, {"open", "--url", "/a"}, {"--tab_id", "-1", "--script", "x"}} {
		if err := c.runUICommand(context.Background(), &commands.Invocation{Args: args}); err == nil {
			t.Fatalf("expected arg error for %v", args)
		}
	}
}
