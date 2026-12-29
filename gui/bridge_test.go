package gui

import (
	"strings"
	"testing"

	"github.com/veypi/aic-pod/core/nearby"
)

// 设置页与登录页同级：平台页（shared/client-host.js）只在 settings 能力声明后才放行 settings_open。
func TestSettingsCapability(t *testing.T) {
	if !hostCapabilities()["settings"] {
		t.Fatal("settings 能力没声明：平台页的设置入口会被拒绝")
	}
	if script := desktopScript(defaultPreferences(), nil); !strings.Contains(script, `"settings":true`) {
		t.Fatal("注入页面的能力表里没有 settings")
	}
	if got, want := hostCapabilities()["nearby"], nearby.BLESupported(); got != want {
		t.Fatalf("nearby capability = %v, want %v", got, want)
	}
	if script := desktopScript(defaultPreferences(), nil); !strings.Contains(script, "nearby_scan") || !strings.Contains(script, "nearby_configure") {
		t.Fatal("注入脚本缺少 aicHost.nearby 方法")
	}
	boot := &tabSessionBoot{URL: "/skills", Session: `{"v":1,"sel":"default","work":null}`}
	script := desktopScript(defaultPreferences(), boot)
	if !strings.Contains(script, `"url":"/skills"`) || strings.Contains(script, "__TAB_SESSION__") {
		t.Fatal("标签会话恢复项未注入 bridge.js")
	}
}
