package gui

import (
	"reflect"
	"testing"

	"github.com/veypi/aic-pod/core/cfg"
)

func TestSettingsUpdate(t *testing.T) {
	upd := settingsUpdate(" /tmp/w ", " 5m ", "", map[string]grantForm{
		"exec": {Policy: cfg.PolicyOpen, Rules: []string{"allow:ls", "  ", "deny:rm"}},
		"fs":   {Policy: cfg.PolicyDeny},
	})
	if upd.WorkDir != "/tmp/w" || upd.ExecTimeout != "5m" || upd.HomePath != "" {
		t.Fatalf("文本项 = %q %q %q", upd.WorkDir, upd.ExecTimeout, upd.HomePath)
	}
	if upd.ExecPolicy != cfg.PolicyOpen || upd.ExecRules == nil || !reflect.DeepEqual(*upd.ExecRules, []string{"allow:ls", "deny:rm"}) {
		t.Fatalf("exec = %q %v", upd.ExecPolicy, upd.ExecRules)
	}
	if upd.FsPolicy != cfg.PolicyDeny || upd.FsRules == nil || len(*upd.FsRules) != 0 {
		t.Fatalf("fs = %q %v（空表要整体替换，不是 nil）", upd.FsPolicy, upd.FsRules)
	}
	if upd.NetRules != nil || upd.SshRules != nil {
		t.Fatal("没给的表不该带")
	}
}

func TestUnchanged(t *testing.T) {
	view := &cfg.SettingsView{
		WorkDir: "/w", ExecTimeout: "30m", HomePath: "/",
		ExecPolicy: cfg.PolicyOpen, ExecRules: []string{"allow:ls"},
		FsPolicy: cfg.PolicyDeny, NetPolicy: cfg.PolicyOpen, SshPolicy: cfg.PolicyDeny,
	}
	same := func(grants map[string]grantForm, workDir string) cfg.SettingsUpdate {
		return settingsUpdate(workDir, "30m", "/", grants)
	}
	full := map[string]grantForm{
		"exec": {cfg.PolicyOpen, []string{"allow:ls", ""}},
		"fs":   {cfg.PolicyDeny, nil},
		"net":  {cfg.PolicyOpen, nil},
		"ssh":  {cfg.PolicyDeny, nil},
	}
	if !unchanged(same(full, "/w"), view) {
		t.Fatal("空行应被丢弃，内容没变")
	}
	if !unchanged(settingsUpdate("", "", "", nil), view) {
		t.Fatal("全空 = 不改")
	}
	for _, tc := range []struct {
		name string
		upd  cfg.SettingsUpdate
	}{
		{"规则变了", same(map[string]grantForm{"exec": {cfg.PolicyOpen, []string{"deny:ls"}}}, "/w")},
		{"policy 变了", same(map[string]grantForm{"fs": {cfg.PolicyOpen, nil}}, "/w")},
		{"work_dir 变了", same(full, "/w2")},
	} {
		if unchanged(tc.upd, view) {
			t.Fatalf("%s 却判成没变", tc.name)
		}
	}
}
