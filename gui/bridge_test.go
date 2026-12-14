package gui

import (
	"strings"
	"testing"
)

// 设置页与登录页同级：平台页（shared/client-host.js）只在 settings 能力声明后才放行 settings_open。
func TestSettingsCapability(t *testing.T) {
	if !hostCapabilities()["settings"] {
		t.Fatal("settings 能力没声明：平台页的设置入口会被拒绝")
	}
	if script := desktopScript(defaultPreferences()); !strings.Contains(script, `"settings":true`) {
		t.Fatal("注入页面的能力表里没有 settings")
	}
}
