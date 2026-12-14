package cfg

import (
	"path/filepath"
	"testing"
)

// TestStateDirEnvOverride：AIC_STATE_DIR 整体改根；相对路径必须拒绝（写错地方比失败更糟）。
func TestStateDirEnvOverride(t *testing.T) {
	isolateConfigDir(t)
	t.Setenv(StateDirEnv, "")
	dir, err := StateDir()
	if err != nil || filepath.Base(dir) != ".aic" {
		t.Fatalf("default StateDir = %q, %v; want $HOME/.aic", dir, err)
	}

	root := filepath.Join(t.TempDir(), "inst-a")
	t.Setenv(StateDirEnv, root)
	if dir, err := StateDir(); err != nil || dir != root {
		t.Fatalf("override StateDir = %q, %v; want %q", dir, err, root)
	}

	t.Setenv(StateDirEnv, "relative/dir")
	if _, err := StateDir(); err == nil {
		t.Fatal("relative AIC_STATE_DIR must be rejected")
	}
}
