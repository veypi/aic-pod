package host

import "testing"

func TestResolveNATSURL(t *testing.T) {
	cases := []struct {
		name string
		host string
		want string
	}{
		{"default-host", "", "wss://ivec-ai.com/api/link"},
		{"https-host", "https://ivec-ai.com", "wss://ivec-ai.com/api/link"},
		{"http-host", "http://localhost:4000", "ws://localhost:4000/api/link"},
		{"no-scheme", "ivec-ai.com", "wss://ivec-ai.com/api/link"},
		{"ws-scheme-kept", "ws://localhost:4000", "ws://localhost:4000/api/link"},
		{"host-with-port", "https://localhost:4000", "wss://localhost:4000/api/link"},
		{"path-prefix", "http://127.0.0.1:4000/rses/aiv", "ws://127.0.0.1:4000/rses/aiv/api/link"},
		{"path-prefix-trailing-slash", "https://ivec-ai.com/rses/aiv/", "wss://ivec-ai.com/rses/aiv/api/link"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ResolveNATSURL(c.host); got != c.want {
				t.Fatalf("ResolveNATSURL(%q) = %q, want %q", c.host, got, c.want)
			}
		})
	}
}
