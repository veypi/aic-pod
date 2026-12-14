package gui

import (
	"slices"
	"strings"

	"github.com/veypi/aic-pod/core/cfg"
	pod "github.com/veypi/aic-pod/exec/pod"
)

// grantKinds 是四张访问授权表（顺序即展示顺序）。
var grantKinds = []string{"exec", "fs", "net", "ssh"}

// grantRule 是一行规则；ID 是稳定键，重排 / 删除时输入框不重建。
type grantRule struct {
	ID   int
	Text string
}

// grantForm 是一张授权表的表单值：policy（deny | open）+ 有序规则行。
type grantForm struct {
	Policy string
	Rules  []string
}

// settingsUpdate 把表单值收成写请求。规则表整体替换（空表即清空），空行丢弃；
// 文本项留空 = 不改。
func settingsUpdate(workDir, execTimeout, homePath string, grants map[string]grantForm) cfg.SettingsUpdate {
	upd := cfg.SettingsUpdate{
		WorkDir:     strings.TrimSpace(workDir),
		ExecTimeout: strings.TrimSpace(execTimeout),
		HomePath:    strings.TrimSpace(homePath),
	}
	for kind, form := range grants {
		rules := make([]string, 0, len(form.Rules))
		for _, r := range form.Rules {
			if r = strings.TrimSpace(r); r != "" {
				rules = append(rules, r)
			}
		}
		switch kind {
		case "exec":
			upd.ExecPolicy, upd.ExecRules = form.Policy, &rules
		case "fs":
			upd.FsPolicy, upd.FsRules = form.Policy, &rules
		case "net":
			upd.NetPolicy, upd.NetRules = form.Policy, &rules
		case "ssh":
			upd.SshPolicy, upd.SshRules = form.Policy, &rules
		}
	}
	return upd
}

// unchanged 报告写请求与当前配置是否一致（一致就不必重启执行层）。
func unchanged(upd cfg.SettingsUpdate, v *cfg.SettingsView) bool {
	if upd.WorkDir != "" && upd.WorkDir != v.WorkDir {
		return false
	}
	if upd.ExecTimeout != "" && upd.ExecTimeout != v.ExecTimeout {
		return false
	}
	if upd.HomePath != "" && upd.HomePath != v.HomePath {
		return false
	}
	for _, t := range []struct {
		policy string
		rules  *[]string
		view   string
		viewR  []string
	}{
		{upd.ExecPolicy, upd.ExecRules, v.ExecPolicy, v.ExecRules},
		{upd.FsPolicy, upd.FsRules, v.FsPolicy, v.FsRules},
		{upd.NetPolicy, upd.NetRules, v.NetPolicy, v.NetRules},
		{upd.SshPolicy, upd.SshRules, v.SshPolicy, v.SshRules},
	} {
		if t.policy != "" && t.policy != t.view {
			return false
		}
		if t.rules != nil && !slices.Equal(*t.rules, t.viewR) {
			return false
		}
	}
	return true
}

// applySettings 保存本机配置并让执行层按新配置重连：配置只落盘，
// 内存里的 cfg.Global 要读回才更新。没改动就什么都不做。
func applySettings(upd cfg.SettingsUpdate) error {
	if unchanged(upd, cfg.SettingsSnapshot()) {
		return nil
	}
	if err := upd.Apply(); err != nil {
		return err
	}
	o, err := cfg.LoadFile()
	if err != nil {
		return err // 文件已落盘；内存配置没变，执行层照旧跑
	}
	// 原地更新：别的包持有的是同一个 *Options，换指针会让它们读到旧配置。
	// 先读回再停起，执行层拿到的才是新配置。
	*cfg.Global = *o
	cfg.Global.Normalize()
	pod.StopHost()
	pod.StartHost()
	return nil
}
