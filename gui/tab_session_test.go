package gui

import (
	"testing"
)

func TestTabSessionRoundTripAndIsolation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AIC_STATE_DIR", dir)
	originA := "http://localhost:4002"
	originB := "http://localhost:4000"
	session := `{"v":1,"sel":"default","work":{"base":"default","layout":{"v":1}}}`

	if err := saveTabSession(originA, "uid-a", "/agents/aic/sessions/s1?tab=x#top", session); err != nil {
		t.Fatal(err)
	}
	got, ok := loadTabSession(originA, "uid-a")
	if !ok || got.URL != "/agents/aic/sessions/s1?tab=x#top" || got.Session != session {
		t.Fatalf("round trip mismatch: %+v, %v", got, ok)
	}
	if _, ok := loadTabSession(originA, "uid-b"); ok {
		t.Fatal("不同账号不能读取同一服务器的标签会话")
	}
	if _, ok := loadTabSession(originB, "uid-a"); ok {
		t.Fatal("不同服务器 origin 不能串标签会话")
	}

	clearTabSession(originA)
	if _, ok := loadTabSession(originA, "uid-a"); ok {
		t.Fatal("登出清理后仍能读到标签会话")
	}
}

func TestNormalizeTabPathRejectsNonWorkspaceTargets(t *testing.T) {
	for _, raw := range []string{
		"", "//evil.com/x", "https://evil.com/x", "/login?redirect=%2Fskills",
		"/vb/api/auth/refresh", "/logout", "/a b", `\\evil`,
	} {
		if _, err := normalizeTabPath(raw); err == nil {
			t.Fatalf("expected rejection: %q", raw)
		}
	}
	for _, raw := range []string{"/", "/skills", "/agents/aic/sessions/s1?x=1#p"} {
		if got, err := normalizeTabPath(raw); err != nil || got != raw {
			t.Fatalf("valid tab path rejected: %q -> %q (%v)", raw, got, err)
		}
	}
}
