package protocol

import "testing"

func TestSubjects(t *testing.T) {
	for _, tc := range []struct {
		want string
		call func() (string, error)
	}{
		{"u.u1.h.abc.2.caps", func() (string, error) { return CapsSubject("u1", "abc", 2) }},
		{"u.u1.h.abc.1.presence", func() (string, error) { return PresenceSubject("u1", "abc", 1) }},
		{"u.u1.h.host_abc.>", func() (string, error) { return HostInboxSubject("u1", "abc") }},
	} {
		got, err := tc.call()
		if err != nil || got != tc.want {
			t.Fatalf("%s %v", got, err)
		}
	}
	for _, bad := range []string{"a.b", "a*", "a>", "a b", ""} {
		if _, err := HostInboxSubject("u1", bad); err == nil {
			t.Fatal("invalid segment admitted")
		}
	}
	if _, err := CapsSubject("u1", "abc", 0); err == nil {
		t.Fatal("invalid credential version admitted")
	}
	subAllow, err := FrontendSubAllowPatterns("u1")
	if err != nil {
		t.Fatal(err)
	}
	wantSub := []string{"u.u1.s.>", "u.u1.h.page.>", "u.u1.h.*.*.rtc", "u.u1.aigc.>", "u.u1._INBOX.>"}
	if len(subAllow) != len(wantSub) {
		t.Fatalf("frontend sub allow = %v", subAllow)
	}
	for i := range wantSub {
		if subAllow[i] != wantSub[i] {
			t.Fatalf("frontend sub allow = %v, want %v", subAllow, wantSub)
		}
	}
	pubDeny, err := FrontendPubDenyPatterns("u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(pubDeny) != 2 || pubDeny[0] != "u.u1.h.*.*.caps" || pubDeny[1] != "u.u1.h.*.*.presence" {
		t.Fatalf("frontend pub deny = %v", pubDeny)
	}
	if _, err := FrontendSubAllowPatterns("bad.id"); err == nil {
		t.Fatal("invalid frontend uid admitted")
	}
}
