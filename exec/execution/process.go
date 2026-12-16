package execution

import (
	"context"
	"errors"
	"io"
	"os/exec"

	"github.com/veypi/vbox"
)

// RunCommand executes a configured vbox command and translates ordinary process
// exits to the shell-facing exit-code boundary. Startup and I/O errors remain
// errors; a nonzero child exit is not a host execution failure.
func RunCommand(ctx context.Context, cmd *vbox.Cmd, in io.Reader, out, errout io.Writer) (int, error) {
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = errout
	err := cmd.Run()
	code := 0
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() != nil {
		return code, ctx.Err()
	}
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return code, err
}
