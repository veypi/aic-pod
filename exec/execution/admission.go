package execution

// admission.go 是 pod 的命令准入面：vsh 不再做任何命令准入，注册命令经
// decorator 判定，物理命令由 adapter 在执行时判定（host/native.go）。

import (
	"context"
	"fmt"

	"github.com/veypi/vsh/commands"
)

// CommandRequest identifies one command invocation for admission.
type CommandRequest struct {
	// Name 是脚本写下的命令记号（裸名或显式路径）。
	Name string
	// Path 是解析出的可执行文件路径；注册命令为空。
	Path string
}

// ExecPolicy 是调用方提供的命令准入实现（EngineConfig.ExecPolicy）。
// nil = 不做准入（cloud）。
type ExecPolicy interface {
	AllowExec(ctx context.Context, req CommandRequest) error
}

// DeniedError 是准入拒绝的错误类型。
type DeniedError struct {
	Subject string
	Reason  string
}

func (e *DeniedError) Error() string {
	return fmt.Sprintf("%s denied: %s", e.Subject, e.Reason)
}

// guardedRegistry 在命令查找时给每个注册命令套上 exec 准入判定。
// 装饰器经 commands.RunCommand 转交，内建命令的 spec 解析与 help/version
// 渲染不受影响。
type guardedRegistry struct {
	inner  commands.CommandRegistry
	policy ExecPolicy
}

func (g guardedRegistry) Register(cmd commands.Command) error {
	return g.inner.Register(cmd)
}

func (g guardedRegistry) RegisterLazy(name string, loader commands.LazyCommandLoader) error {
	return g.inner.RegisterLazy(name, loader)
}

func (g guardedRegistry) Lookup(name string) (commands.Command, bool) {
	cmd, ok := g.inner.Lookup(name)
	if !ok {
		return nil, false
	}
	return guardedCommand{name: name, inner: cmd, policy: g.policy}, true
}

func (g guardedRegistry) Names() []string {
	return g.inner.Names()
}

type guardedCommand struct {
	name   string
	inner  commands.Command
	policy ExecPolicy
}

func (g guardedCommand) Name() string {
	return g.name
}

func (g guardedCommand) Run(ctx context.Context, inv *commands.Invocation) error {
	if err := g.policy.AllowExec(ctx, CommandRequest{Name: g.name}); err != nil {
		return commands.Exitf(inv, 126, "%v", err)
	}
	return commands.RunCommand(ctx, g.inner, inv)
}
