package cfg

import (
	"os"
	"path/filepath"
	"testing"
)

func writeRawConfig(t *testing.T, body string) {
	t.Helper()
	p, err := GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestApplyListSemantics：授权列表 nil = 保持现状，空数组 = 整体清空
// （空数组是 grant --permanent 的唯一回撤出口，不能被无关保存清掉）。
func TestApplyListSemantics(t *testing.T) {
	isolateConfigDir(t)
	writeRawConfig(t, "fs_policy: deny\nfs_rules: ['rw:/workspace']\nssh_rules: ['allow:a:22']\n")
	// nil 列表：不动现有清单
	if err := (&SettingsUpdate{FsPolicy: "deny"}).Apply(); err != nil {
		t.Fatal(err)
	}
	o, err := LoadFile()
	if err != nil || len(o.FsRules) != 1 || o.FsRules[0] != "rw:/workspace" || len(o.SshRules) != 1 {
		t.Fatalf("nil lists must keep current entries: %+v (%v)", o, err)
	}
	// 空数组：整体清空
	empty := []string{}
	if err := (&SettingsUpdate{FsRules: &empty}).Apply(); err != nil {
		t.Fatal(err)
	}
	o, err = LoadFile()
	if err != nil || len(o.FsRules) != 0 {
		t.Fatalf("empty list must clear entries: %+v (%v)", o, err)
	}
}

// TestApplyWorkDirExpandsHome：work_dir 的 ~ 展开并落盘为绝对路径。
func TestApplyWorkDirExpandsHome(t *testing.T) {
	dir := isolateConfigDir(t)
	writeRawConfig(t, "host: https://ivec-ai.com\n")
	target := filepath.Join(dir, "work")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (&SettingsUpdate{WorkDir: "~/work"}).Apply(); err != nil {
		t.Fatal(err)
	}
	o, err := LoadFile()
	if err != nil || o.WorkDir != target {
		t.Fatalf("work_dir = %q, want %q (%v)", o.WorkDir, target, err)
	}
}

// TestBoundHostID：凭证首段即 host_id（4 段格式）。
func TestBoundHostID(t *testing.T) {
	if got := BoundHostID("abcdef.0011.2233.4455"); got != "abcdef" {
		t.Fatalf("BoundHostID = %q", got)
	}
	if got := BoundHostID("not-a-credential"); got != "" {
		t.Fatalf("malformed credential must yield empty host_id, got %q", got)
	}
}

// TestApplyLandsDespiteBrokenFile：文件内容不构成保存门——旧键/坏 YAML 下
// 设置保存照常落盘。
func TestApplyLandsDespiteBrokenFile(t *testing.T) {
	for _, body := range []string{
		"fs_deny: [/private/**]\nfs_allow: [/work]\n",
		"[broken yaml\n",
	} {
		t.Run(body, func(t *testing.T) {
			isolateConfigDir(t)
			writeRawConfig(t, body)
			if err := (&SettingsUpdate{HomePath: "/agents"}).Apply(); err != nil {
				t.Fatalf("apply must land regardless of file content: %v", err)
			}
			o, err := LoadFile()
			if err != nil || o.HomePath != "/agents" {
				t.Fatalf("home_path = %q (%v)", o.HomePath, err)
			}
		})
	}
}

// TestApplyPartialKeepsWorkDirAndTimeout：部分提交（只给 host）不得清空
// work_dir 与 exec_timeout——install.sh 这类调用方只写显式给出的项，
// 旧实现无条件覆盖会把工作目录与超时回落成默认。
func TestApplyPartialKeepsWorkDirAndTimeout(t *testing.T) {
	dir := isolateConfigDir(t)
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	writeRawConfig(t, "host: https://old.example\nwork_dir: "+work+"\nexec_timeout: 45m\n")

	if err := (&SettingsUpdate{Host: "https://ivec-ai.com"}).Apply(); err != nil {
		t.Fatal(err)
	}
	o, err := LoadFile()
	if err != nil {
		t.Fatal(err)
	}
	if o.Host != "https://ivec-ai.com" {
		t.Fatalf("host = %q, want the submitted value", o.Host)
	}
	if o.WorkDir != work {
		t.Fatalf("work_dir = %q, want unchanged %q", o.WorkDir, work)
	}
	if o.ExecTimeout != "45m" {
		t.Fatalf("exec_timeout = %q, want unchanged 45m", o.ExecTimeout)
	}

	// 显式给值时照常覆盖。
	if err := (&SettingsUpdate{WorkDir: work, ExecTimeout: "10m"}).Apply(); err != nil {
		t.Fatal(err)
	}
	o, err = LoadFile()
	if err != nil {
		t.Fatal(err)
	}
	if o.WorkDir != work || o.ExecTimeout != "10m" {
		t.Fatalf("explicit values must land: work_dir=%q exec_timeout=%q", o.WorkDir, o.ExecTimeout)
	}
}
