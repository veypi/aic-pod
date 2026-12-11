// Package creds 负责设备凭据的派生与落盘：Ensure 用登录会话从平台换取设备凭据，
// 写回 ~/.aic/config.yaml 的 key（唯一落盘处）。
//
// 交互层（interact）与执行层（exec/host）各自从 cfg.Global.Key 读同一份凭据，
// 不经过本包；会话凭据（登录态）只服务桌面壳与移动端，本包不读取。
package creds

import (
	"strings"

	"github.com/veypi/aic-pod/core/cfg"
)

// load 读取本机设备凭据；未绑定返回空串。
func load() string { return strings.TrimSpace(cfg.Global.Key) }

// save 把设备凭据写回 config.yaml（唯一落盘处）。
func save(key string) error {
	o, err := cfg.LoadFile()
	if err != nil {
		return err
	}
	o.Key = key
	return cfg.Save(o)
}
