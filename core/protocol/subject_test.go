package protocol

import "testing"

func TestSubjects(t *testing.T) {
	for _, tc := range []struct {
		want string
		call func() (string, error)
	}{
		{"u.u1.hup.abc.caps", func() (string, error) { return CapsSubject("u1", "abc") }},
		{"u.u1.hup.abc.presence", func() (string, error) { return PresenceSubject("u1", "abc") }},
		{"u.u1.hdn.abc.tools.req", func() (string, error) { return HostToolReqSubject("u1", "abc") }},
		{"u.u1.hdn.abc.rtc.in", func() (string, error) { return HostRTCInSubject("u1", "abc") }},
		{"u.u1.hdn.web_0123456789abcdef0123456789abcdef.tools.req", func() (string, error) {
			return HostToolReqSubject("u1", "web_0123456789abcdef0123456789abcdef")
		}},
	} {
		got, err := tc.call()
		if err != nil || got != tc.want {
			t.Fatalf("%s %v, want %s", got, err, tc.want)
		}
	}
	for _, bad := range []string{"a.b", "a*", "a>", "a b", ""} {
		if _, err := HostToolReqSubject("u1", bad); err == nil {
			t.Fatal("invalid host segment admitted")
		}
		if _, err := HostRTCInSubject(bad, "abc"); err == nil {
			t.Fatal("invalid uid segment admitted")
		}
	}
}
