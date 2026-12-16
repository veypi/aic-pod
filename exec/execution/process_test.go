package execution

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/veypi/vbox"
)

func TestRunCommandFixture(t *testing.T) {
	switch os.Getenv("AIC_EXECUTION_RUN_COMMAND_FIXTURE") {
	case "":
		return
	case "exit7":
		_, _ = os.Stdout.WriteString("out")
		_, _ = os.Stderr.WriteString("err")
		os.Exit(7)
	case "sleep":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
}

func TestRunCommandTranslatesExitError(t *testing.T) {
	cmd := vbox.Command(os.Args[0], "-test.run=^TestRunCommandFixture$")
	cmd.Env = []string{"AIC_EXECUTION_RUN_COMMAND_FIXTURE=exit7"}
	cmd.NoSandbox = true
	var stdout, stderr bytes.Buffer
	code, err := RunCommand(context.Background(), cmd, nil, &stdout, &stderr)
	if err != nil || code != 7 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if stdout.String() != "out" || stderr.String() != "err" {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestRunCommandPreservesCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	cmd := vbox.CommandContext(ctx, os.Args[0], "-test.run=^TestRunCommandFixture$")
	cmd.Env = []string{"AIC_EXECUTION_RUN_COMMAND_FIXTURE=sleep"}
	cmd.NoSandbox = true
	if _, err := RunCommand(ctx, cmd, nil, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancellation error = %v", err)
	}
}

func TestRunCommandPreservesStartError(t *testing.T) {
	cmd := vbox.Command("definitely-not-a-program-xyz")
	cmd.NoSandbox = true
	if _, err := RunCommand(context.Background(), cmd, nil, nil, nil); err == nil {
		t.Fatal("missing program returned no error")
	}
}
