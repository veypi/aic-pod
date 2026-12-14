package gui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/veypi/aic-pod/core/cfg"
)

// preferences 是设备级偏好（主题 / 界面语言）：平台页经 aicHost theme_* / locale_*
// 读写，变更广播给所有页面；原生窗口（登录页等）也跟这份。
type preferences struct {
	Theme  string `json:"theme"`
	Locale string `json:"locale"`
}

// 取值白名单与平台页 shared/client-host.js 一致。
const (
	themeAuto  = "auto"
	themeLight = "light"
	themeDark  = "dark"

	localeSystem = "system"
	localeZhCN   = "zh-CN"
	localeEnUS   = "en-US"
)

var (
	themeValues  = map[string]bool{themeAuto: true, themeLight: true, themeDark: true}
	localeValues = map[string]bool{localeSystem: true, localeZhCN: true, localeEnUS: true}
)

func defaultPreferences() preferences {
	return preferences{Theme: themeAuto, Locale: localeSystem}
}

// loadPreferences 读 <状态根>/preferences.json；不存在、损坏或取值非法用默认值。
func loadPreferences() preferences {
	p := defaultPreferences()
	dir, err := cfg.StateDir()
	if err != nil {
		return p
	}
	if b, err := os.ReadFile(filepath.Join(dir, "preferences.json")); err == nil {
		_ = json.Unmarshal(b, &p)
	}
	if !themeValues[p.Theme] {
		p.Theme = themeAuto
	}
	if !localeValues[p.Locale] {
		p.Locale = localeSystem
	}
	return p
}

func (p preferences) save() error {
	dir, err := cfg.StateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "preferences.json"), b, 0o600)
}

// set 校验并改一项；值非法返回错误。
func (p *preferences) set(kind, value string) error {
	switch kind {
	case "theme":
		if !themeValues[value] {
			return fmt.Errorf("invalid theme preference: %q", value)
		}
		p.Theme = value
	case "locale":
		if !localeValues[value] {
			return fmt.Errorf("invalid locale preference: %q", value)
		}
		p.Locale = value
	default:
		return fmt.Errorf("unknown preference: %s", kind)
	}
	return nil
}

func (p preferences) get(kind string) string {
	if kind == "theme" {
		return p.Theme
	}
	return p.Locale
}
