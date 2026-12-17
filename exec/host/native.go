package host

import (
	"context"
	"path"
	"runtime"
	"strings"

	"github.com/veypi/aic-pod/exec/execution"
	"github.com/veypi/aic-pod/exec/gitx"

	"github.com/veypi/vbox"
	"github.com/veypi/vsh/commands"
)

// resolveFileCommand constructs an ordinary vsh command for a resolved file.
// vsh 不再做命令准入：物理命令的 exec 准入在执行时由本 adapter 判定，
// 当次创建并配置 vbox.Cmd；本 resolver 不做 SSH/Git/名字拦截，解析期不执行。
func (c *Client) resolveFileCommand(_ context.Context, req commands.FileCommandRequest) (commands.Command, error) {
	name := nativeCommandName(req.Path, req.InvokedName)
	return commands.DefineCommand(name, func(ctx context.Context, inv *commands.Invocation) error {
		if err := c.perms.AllowExec(ctx, execution.CommandRequest{Name: req.InvokedName, Path: req.Path}); err != nil {
			return commands.Exitf(inv, 126, "%v", err)
		}
		return c.runFileCommand(ctx, req.Path, inv)
	}), nil
}

// registerManagedGit explicitly registers the optional Pod git command. SSH
// transport belongs to gitx; other subcommands use the trusted system binary
// through the same vbox-backed implementation. Absolute native git never enters it.
func (c *Client) registerManagedGit(reg *commands.Registry) error {
	gitPath, err := gitx.TrustedBinary()
	if err != nil {
		return nil
	}
	return reg.RegisterGuarded(commands.DefineCommand("git", func(ctx context.Context, inv *commands.Invocation) error {
		handled, err := c.git.Managed(ctx, inv)
		if handled {
			return err
		}
		return c.runFileCommand(ctx, gitPath, inv)
	}))
}

func nativeCommandName(resolvedPath, invokedName string) string {
	if strings.Contains(invokedName, "/") {
		return resolvedPath
	}
	name := path.Base(resolvedPath)
	if runtime.GOOS == "windows" {
		name = strings.ToLower(name)
		for _, ext := range []string{".exe", ".com", ".bat", ".cmd"} {
			name = strings.TrimSuffix(name, ext)
		}
	}
	return name
}

func (c *Client) runFileCommand(ctx context.Context, resolvedPath string, inv *commands.Invocation) error {
	wd := vbox.HostPathToOS(inv.Cwd)
	argv0 := vbox.HostPathToOS(resolvedPath)
	cmd := c.procs.CommandContext(ctx, argv0, inv.Args...)
	if inv.Argv0 != nil {
		cmd.Args[0] = *inv.Argv0
	}
	cmd.Dir = wd
	cmd.Env = HostEnvToOS(inv.Env)
	cmd.NoSandbox = execution.NoSandboxFromContext(ctx)
	cmd.Policy = c.nativePolicy(ctx, wd, nativeCommandName(resolvedPath, ""))
	stdout, flushStdout := execution.TextOutput(inv.Stdout)
	stderr, flushStderr := execution.TextOutput(inv.Stderr)
	defer func() {
		_ = flushStdout()
		_ = flushStderr()
	}()
	code, err := execution.RunCommand(ctx, cmd, inv.Stdin, stdout, stderr)
	if err != nil {
		return commands.Exitf(inv, 126, "%s: %v", resolvedPath, err)
	}
	if code != 0 {
		return &commands.ExitError{Code: code}
	}
	return nil
}
