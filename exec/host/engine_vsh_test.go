package host

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/veypi/aic-pod/exec/execution"
)

func TestIsConfiguredPlaintextPlatform(t *testing.T) {
	cases := []struct {
		name   string
		target string
		host   string
		want   bool
	}{
		{name: "配置的平台 http 地址放行", target: "http://host.docker.internal:4002/skills/cloud/x/api/scan", host: "http://host.docker.internal:4002", want: true},
		{name: "配置即信任的内网域名", target: "http://self.domain/api/x", host: "http://self.domain", want: true},
		{name: "省略端口与显式 80 等价", target: "http://self.domain:80/api/x", host: "http://self.domain", want: true},
		{name: "主机名大小写不敏感", target: "http://Self.Domain/api/x", host: "http://self.domain:80", want: true},
		{name: "第三方 http 地址仍拒绝", target: "http://evil.example.com/skills/cloud/x/api/scan", host: "http://host.docker.internal:4002", want: false},
		{name: "端口不同不是同一端点", target: "http://self.domain:9999/api/x", host: "http://self.domain:4002", want: false},
		{name: "配置为 https 时请求 http 不放行", target: "http://self.domain/api/x", host: "https://self.domain", want: false},
		{name: "https 请求无需此豁免", target: "https://self.domain/api/x", host: "http://self.domain", want: false},
		{name: "空配置不放行", target: "http://self.domain/api/x", host: "", want: false},
		{name: "非法配置不放行", target: "http://self.domain/api/x", host: "not a url", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.target)
			if err != nil {
				t.Fatalf("parse target: %v", err)
			}
			if got := isConfiguredPlaintextPlatform(u, tc.host); got != tc.want {
				t.Fatalf("isConfiguredPlaintextPlatform(%q, %q) = %v, want %v", tc.target, tc.host, got, tc.want)
			}
		})
	}
}

func TestHostCurlInjectsAuthForCloudFS(t *testing.T) {
	c, fake, _ := setupPullPush(t, nil)
	e, err := c.engine()
	if err != nil {
		t.Fatal(err)
	}
	tok, err := c.bearerToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	run := func(script string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r, err := e.Exec(ctx, execution.ExecRequest{
			SessionKey: "curl-auth-test", Script: script,
			WorkDir: hostCanonical(c.options().WorkDir),
		})
		if err != nil {
			t.Fatalf("%s: %v", script, err)
		}
		if r.ExitCode != 0 {
			t.Fatalf("%s: exit=%d stderr=%s", script, r.ExitCode, r.Stderr)
		}
	}

	run("curl -sS -o got.txt /fs/cloud/u/u1/file.txt")
	got, err := os.ReadFile(filepath.Join(c.options().WorkDir, "got.txt"))
	if err != nil || string(got) != "hello" {
		t.Fatalf("downloaded file = %q, err=%v", got, err)
	}
	if fake.lastAuth != "Bearer "+tok {
		t.Fatalf("/fs/cloud Authorization = %q, want Bearer device token", fake.lastAuth)
	}

	fake.lastAuth = ""
	run("curl -sS -o other.txt /api/other")
	if fake.lastAuth != "" {
		t.Fatalf("non-prefix platform path leaked Authorization: %q", fake.lastAuth)
	}
}
