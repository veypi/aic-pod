package cfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServerKey(t *testing.T) {
	cases := map[string]string{
		"http://localhost:4002":    "localhost_4002_http",
		"https://ivec-ai.com":      "ivec-ai.com",
		"https://ivec-ai.com:443":  "ivec-ai.com",
		"http://ivec-ai.com:80":    "ivec-ai.com_http",
		"https://ivec-ai.com:8443": "ivec-ai.com_8443",
		"http://192.168.31.3:4002": "192.168.31.3_4002_http",
		"https://IVEC-AI.com":      "ivec-ai.com",
		"https://ivec-ai.com/":     "ivec-ai.com",
		"ivec-ai.com":              "ivec-ai.com",
		"":                         "",
	}
	for host, want := range cases {
		if got := ServerKey(host); got != want {
			t.Errorf("ServerKey(%q) = %q, want %q", host, got, want)
		}
	}
	if ServerKey("https://example.com/a") == ServerKey("https://example.com/b") {
		t.Fatal("different server paths must not share a profile")
	}
	if ServerKey("https://example.com/a/") != ServerKey("https://EXAMPLE.com/a") {
		t.Fatal("equivalent server URLs must share a profile")
	}
	if ServerKey("http://example.com") == ServerKey("https://example.com") {
		t.Fatal("different schemes must not share a profile")
	}
}

func TestSaveSplitsGlobalAndServer(t *testing.T) {
	isolateConfigDir(t)
	o := &Options{
		Host: "http://localhost:4002", Key: "h1.secret",
		WorkDir: "/workspace", FsPolicy: "deny", FsRules: []string{"rw:/workspace"},
	}
	if err := Save(o); err != nil {
		t.Fatal(err)
	}
	gp, _ := GlobalPath()
	gdata, err := os.ReadFile(gp)
	if err != nil {
		t.Fatal(err)
	}
	// global：本机项与 host 在，key 与授权字段不在。
	if !strings.Contains(string(gdata), "work_dir: /workspace") || !strings.Contains(string(gdata), "host: http://localhost:4002") {
		t.Fatalf("global missing local fields: %s", gdata)
	}
	for _, k := range []string{"key:", "fs_policy:", "fs_rules:"} {
		if strings.Contains(string(gdata), k) {
			t.Fatalf("global must not carry server field %s: %s", k, gdata)
		}
	}
	// 服务器层：host/key/授权都在。
	sp, _ := serverConfigPath(o.Host)
	sdata, err := os.ReadFile(sp)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"host: http://localhost:4002", "key: h1.secret", "fs_policy: deny", "rw:/workspace"} {
		if !strings.Contains(string(sdata), want) {
			t.Fatalf("server config missing %q: %s", want, sdata)
		}
	}
	got, err := LoadFile()
	if err != nil {
		t.Fatal(err)
	}
	if got.Key != "h1.secret" || got.WorkDir != "/workspace" || got.FsPolicy != "deny" || len(got.FsRules) != 1 {
		t.Fatalf("round trip mismatch: %+v", got)
	}
}

// TestSwitchServerKeepsAuthorizationPerServer 是分层要解决的核心场景：
// A 开权限 → 切 B（没有 A 的）→ 切回 A（还在）→ B 自己开的也各自独立。
func TestSwitchServerKeepsAuthorizationPerServer(t *testing.T) {
	isolateConfigDir(t)
	a := &Options{Host: "http://a.example", Key: "keyA", WorkDir: "/w", FsPolicy: "deny", FsRules: []string{"rw:/a"}}
	if err := Save(a); err != nil {
		t.Fatal(err)
	}
	b, err := SwitchServer("http://b.example")
	if err != nil {
		t.Fatal(err)
	}
	if b.Host != "http://b.example" {
		t.Fatalf("host = %q", b.Host)
	}
	if b.Key != "" {
		t.Fatalf("B must not inherit A's credential: %q", b.Key)
	}
	if len(b.FsRules) != 0 {
		t.Fatalf("B must not inherit A's rules: %v", b.FsRules)
	}
	if b.WorkDir != "/w" {
		t.Fatalf("local work_dir must carry over: %q", b.WorkDir)
	}
	// B 开自己的规则并保存。
	b.FsRules = []string{"rw:/b"}
	if err := Save(b); err != nil {
		t.Fatal(err)
	}
	back, err := SwitchServer("http://a.example")
	if err != nil {
		t.Fatal(err)
	}
	if back.Key != "keyA" || len(back.FsRules) != 1 || back.FsRules[0] != "rw:/a" {
		t.Fatalf("A's profile must be restored: key=%q rules=%v", back.Key, back.FsRules)
	}
	bb, err := SwitchServer("http://b.example")
	if err != nil {
		t.Fatal(err)
	}
	if len(bb.FsRules) != 1 || bb.FsRules[0] != "rw:/b" {
		t.Fatalf("B's own rules must persist: %v", bb.FsRules)
	}
}

func TestMigrateLegacy(t *testing.T) {
	isolateConfigDir(t)
	lp, _ := legacyPath()
	if err := os.MkdirAll(filepath.Dir(lp), 0o700); err != nil {
		t.Fatal(err)
	}
	body := "host: http://localhost:4002\nkey: legacy-secret\nwork_dir: /legacy\nfs_policy: deny\nfs_rules: ['rw:/legacy']\n"
	if err := os.WriteFile(lp, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateLegacy(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lp); !os.IsNotExist(err) {
		t.Fatal("legacy config should be renamed away")
	}
	if _, err := os.Stat(lp + ".migrated"); err != nil {
		t.Fatal("legacy backup missing")
	}
	o, err := LoadFile()
	if err != nil {
		t.Fatal(err)
	}
	if o.Key != "legacy-secret" || o.WorkDir != "/legacy" || o.FsPolicy != "deny" || len(o.FsRules) != 1 {
		t.Fatalf("migrated config mismatch: %+v", o)
	}
	// 已是新结构：再迁移是 no-op。
	if err := MigrateLegacy(); err != nil {
		t.Fatal(err)
	}
}

func TestListServers(t *testing.T) {
	isolateConfigDir(t)
	for _, o := range []*Options{
		{Host: "http://a.example", Key: "ka"},
		{Host: "http://b.example:4002", Key: "kb"},
	} {
		if err := Save(o); err != nil {
			t.Fatal(err)
		}
	}
	list, err := ListServers()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("servers = %v", list)
	}
	hosts := map[string]bool{}
	for _, s := range list {
		hosts[s.Host] = true
	}
	if !hosts["http://a.example"] || !hosts["http://b.example:4002"] {
		t.Fatalf("unexpected hosts: %v", hosts)
	}
}

func TestListServersDedupesByCanonicalKey(t *testing.T) {
	isolateConfigDir(t)
	stateDir, err := StateDir()
	if err != nil {
		t.Fatal(err)
	}
	// 模拟 ServerKey 规则演进后留下的同地址新旧双目录（老目录无 _http 后缀）。
	dirs := []string{"192.168.31.3_4002", "192.168.31.3_4002_http", "192.168.31.3_4000", "192.168.31.3_4000_http"}
	for _, name := range dirs {
		d := filepath.Join(stateDir, "servers", name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		host := "http://192.168.31.3:4000"
		if strings.Contains(name, "4002") {
			host = "http://192.168.31.3:4002"
		}
		if err := os.WriteFile(filepath.Join(d, "config.yaml"), []byte("host: "+host+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list, err := ListServers()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 deduped servers, got %v", list)
	}
	if list[0].Host != "http://192.168.31.3:4000" || list[1].Host != "http://192.168.31.3:4002" {
		t.Fatalf("expected hosts sorted by address, got %v", list)
	}
	for _, sv := range list {
		if sv.Key != ServerKey(sv.Host) {
			t.Fatalf("expected canonical dir key for %s, got %s", sv.Host, sv.Key)
		}
	}
}
