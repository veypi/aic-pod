// Package creds 是设备凭证状态的唯一所有者：执行层、交互层、界面都从这里读，
// 也只有这里写。落盘在当前服务器配置层的 key（flag/env 覆盖优先），同进程调用方
// 立刻看到新值。
package creds

import (
	"fmt"
	"strings"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/protocol"
)

// Current 返回当前设备凭证；未绑定为空。
func Current() string { return strings.TrimSpace(cfg.Global.Key) }

// Bind 校验并保存设备凭证（无界面绑定：平台设备页给的 <host_id>.<credential>）。
func Bind(key string) error {
	if _, err := protocol.ParseDeviceCredential(key); err != nil {
		return fmt.Errorf("invalid device credential (expect <host_id>.<credential> from the platform device page): %w", err)
	}
	return save(key)
}

// Clear 清除设备凭证（保留 host / work_dir 等其余设置）。
func Clear() error { return save("") }

// save 写回当前服务器配置层并同步 cfg.Global.Key。
func save(key string) error {
	unlock := cfg.LockUpdate()
	defer unlock()
	o, err := cfg.LoadFile()
	if err != nil {
		return err
	}
	o.Key = key
	if err := cfg.Save(o); err != nil {
		return err
	}
	cfg.Global.Key = key
	return nil
}
