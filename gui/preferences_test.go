package gui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPreferencesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("USERPROFILE", dir) // windows 上 os.UserHomeDir 取 USERPROFILE

	if p := loadPreferences(); p != defaultPreferences() {
		t.Fatalf("缺省偏好 = %+v, want %+v", p, defaultPreferences())
	}
	p := preferences{Theme: themeDark, Locale: localeZhCN}
	if err := p.save(); err != nil {
		t.Fatal(err)
	}
	if got := loadPreferences(); got != p {
		t.Fatalf("读回 = %+v, want %+v", got, p)
	}

	// 非法取值：写入被拒，文件里原值不变。
	if err := p.set("theme", "system"); err == nil {
		t.Fatal("theme=system 必须被拒")
	}
	if err := p.set("locale", "fr-FR"); err == nil {
		t.Fatal("locale=fr-FR 必须被拒")
	}
	if err := p.set("nope", "x"); err == nil {
		t.Fatal("未知偏好必须被拒")
	}
	if got := loadPreferences(); got != (preferences{Theme: themeDark, Locale: localeZhCN}) {
		t.Fatalf("被拒的写入不该落盘：%+v", got)
	}

	// 损坏的文件回落到默认值。
	if err := os.MkdirAll(dir+"/.aic", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".aic", "preferences.json"), []byte(`{"theme":"neon","locale":42}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadPreferences(); got != defaultPreferences() {
		t.Fatalf("损坏文件应回落缺省：%+v", got)
	}
}

func TestHostPreferenceProtocol(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("USERPROFILE", dir) // windows 上 os.UserHomeDir 取 USERPROFILE

	var events []string
	h := newHost(nil, defaultPreferences())
	h.emit = func(kind, value string) { events = append(events, kind+"="+value) }

	// get 返回 {value}
	res, err := h.Call("theme_get", nil)
	if err != nil || res.(map[string]any)["value"] != themeAuto {
		t.Fatalf("theme_get = %v, %v", res, err)
	}
	// set：合法值落盘、返回 {value}、广播一次
	res, err = h.Call("theme_set", json.RawMessage(`{"value":"dark"}`))
	if err != nil || res.(map[string]any)["value"] != themeDark {
		t.Fatalf("theme_set = %v, %v", res, err)
	}
	if len(events) != 1 || events[0] != "theme=dark" {
		t.Fatalf("events = %v", events)
	}
	if got := loadPreferences().Theme; got != themeDark {
		t.Fatalf("落盘 theme = %q", got)
	}
	// 无变化的 set：返回当前值，不广播
	if _, err := h.Call("theme_set", json.RawMessage(`{"value":"dark"}`)); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("无变化不该广播：%v", events)
	}
	// 白名单外 / 非字符串 / 缺 value：一律拒绝
	for _, bad := range []string{`{"value":"system"}`, `{"value":7}`, `{}`, `null`} {
		if _, err := h.Call("theme_set", json.RawMessage(bad)); err == nil {
			t.Fatalf("theme_set %s 必须被拒", bad)
		}
	}
	if _, err := h.Call("locale_set", json.RawMessage(`{"value":"zh-CN"}`)); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[1] != "locale=zh-CN" {
		t.Fatalf("events = %v", events)
	}
	// 未声明的能力（页面侧会先拦，这里兜底）
	if _, err := h.Call("deeplink_open", nil); err == nil {
		t.Fatal("未实现的方法必须报错")
	}
}
