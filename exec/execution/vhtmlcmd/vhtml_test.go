package vhtmlcmd

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	gbruntime "github.com/veypi/vsh"
	"github.com/veypi/vsh/commands"
)

func newRegistry(tb testing.TB) *commands.Registry {
	tb.Helper()
	registry := gbruntime.DefaultRegistry()
	if err := Register(registry); err != nil {
		tb.Fatalf("Register(vhtml) error = %v", err)
	}
	return registry
}

func newSession(tb testing.TB) *gbruntime.Session {
	tb.Helper()
	rt, err := gbruntime.New(gbruntime.WithConfig(&gbruntime.Config{Registry: newRegistry(tb)}))
	if err != nil {
		tb.Fatalf("runtime.New() error = %v", err)
	}
	session, err := rt.NewSession(context.Background())
	if err != nil {
		tb.Fatalf("NewSession() error = %v", err)
	}
	return session
}

func writeSessionFile(tb testing.TB, session *gbruntime.Session, name, content string) {
	tb.Helper()
	ctx := context.Background()
	if err := session.FileSystem().MkdirAll(ctx, path.Dir(name), 0o755); err != nil {
		tb.Fatalf("MkdirAll(%s) error = %v", path.Dir(name), err)
	}
	file, err := session.FileSystem().OpenFile(ctx, name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		tb.Fatalf("OpenFile(%s) error = %v", name, err)
	}
	if _, err := file.Write([]byte(content)); err != nil {
		_ = file.Close()
		tb.Fatalf("Write(%s) error = %v", name, err)
	}
	if err := file.Close(); err != nil {
		tb.Fatalf("Close(%s) error = %v", name, err)
	}
}

func exec(tb testing.TB, session *gbruntime.Session, script string) *gbruntime.ExecutionResult {
	tb.Helper()
	result, err := session.Exec(context.Background(), &gbruntime.ExecutionRequest{Script: script + "\n"})
	if err != nil {
		tb.Fatalf("Exec(%q) error = %v", script, err)
	}
	return result
}

func TestRegisterAddsCommandOnce(t *testing.T) {
	t.Parallel()
	registry := gbruntime.DefaultRegistry()
	if err := Register(registry); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if !slices.Contains(registry.Names(), "vhtml") {
		t.Fatalf("Names() missing vhtml: %v", registry.Names())
	}
	if err := Register(registry); err == nil {
		t.Fatal("second Register() = nil, want already-registered error")
	}
}

func TestHelpWithoutArgs(t *testing.T) {
	t.Parallel()
	res := exec(t, newSession(t), "vhtml")
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0; stderr=%q", res.ExitCode, res.Stderr)
	}
	if !strings.Contains(res.Stdout, "vhtml check") {
		t.Fatalf("stdout = %q, want usage", res.Stdout)
	}
}

func TestCheckCleanReportsOK(t *testing.T) {
	t.Parallel()
	session := newSession(t)
	writeSessionFile(t, session, "/work/ui/index.html",
		`<body><v-card v-for="it in items"><span :title="it.name">{{ it.title }}</span></v-card>
<script setup>items = []</script></body>`)
	res := exec(t, session, "cd /work && vhtml check ui")
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0; stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	if !strings.Contains(res.Stdout, "vhtml check: OK") {
		t.Fatalf("stdout = %q, want OK", res.Stdout)
	}
}

func TestCheckFindingsExitOneWithTextAndJSON(t *testing.T) {
	t.Parallel()
	session := newSession(t)
	writeSessionFile(t, session, "/work/ui/bad.html", `<body><input v:value="items[index]"></body>`)

	text := exec(t, session, "cd /work && vhtml check ui/bad.html")
	if text.ExitCode != 1 {
		t.Fatalf("ExitCode = %d, want 1; stdout=%q stderr=%q", text.ExitCode, text.Stdout, text.Stderr)
	}
	if !strings.Contains(text.Stdout, "ui/bad.html:1:") || !strings.Contains(text.Stdout, "static property path") {
		t.Fatalf("stdout = %q, want finding line", text.Stdout)
	}

	asJSON := exec(t, session, "cd /work && vhtml check --json ui/bad.html")
	if asJSON.ExitCode != 1 {
		t.Fatalf("json ExitCode = %d, want 1; stderr=%q", asJSON.ExitCode, asJSON.Stderr)
	}
	var findings []struct {
		File     string `json:"file"`
		Line     int    `json:"line"`
		Col      int    `json:"col"`
		Severity string `json:"severity"`
		Kind     string `json:"kind"`
		Message  string `json:"message"`
	}
	if err := json.Unmarshal([]byte(asJSON.Stdout), &findings); err != nil {
		t.Fatalf("json output = %q, error = %v", asJSON.Stdout, err)
	}
	if len(findings) != 1 || findings[0].Kind != "syntax" || findings[0].Severity != "E" {
		t.Fatalf("findings = %+v, want single E/syntax", findings)
	}
}

func TestCheckNoFilesWarnsWithoutOK(t *testing.T) {
	t.Parallel()
	session := newSession(t)
	res := exec(t, session, "vhtml check nope")
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0; stderr=%q", res.ExitCode, res.Stderr)
	}
	if strings.Contains(res.Stdout, "OK") {
		t.Fatalf("stdout = %q, want no OK line when nothing was checked", res.Stdout)
	}
	if !strings.Contains(res.Stderr, "vhtml check:") {
		t.Fatalf("stderr = %q, want warning", res.Stderr)
	}
}

func TestUnsupportedSubcommandAndUnknownFlag(t *testing.T) {
	t.Parallel()
	session := newSession(t)
	for _, script := range []string{"vhtml serve", "vhtml check --nope"} {
		res := exec(t, session, script)
		if res.ExitCode != 2 {
			t.Fatalf("%s: ExitCode = %d, want 2; stdout=%q stderr=%q", script, res.ExitCode, res.Stdout, res.Stderr)
		}
		if res.Stderr == "" {
			t.Fatalf("%s: stderr empty, want diagnostic", script)
		}
	}
}

func TestCheckSkipsNoiseDirsInsideSessionFS(t *testing.T) {
	t.Parallel()
	session := newSession(t)
	writeSessionFile(t, session, "/work/ui/ok.html", `<body>{{ ok }}</body>`)
	writeSessionFile(t, session, "/work/node_modules/dep/bad.html", `<body>{{ foo bar baz ( }}</body>`)
	writeSessionFile(t, session, "/work/dist/bad.html", `<body>{{ foo bar baz ( }}</body>`)
	res := exec(t, session, "cd /work && vhtml check .")
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0; stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	if !strings.Contains(res.Stdout, "vhtml check: OK") {
		t.Fatalf("stdout = %q, want OK", res.Stdout)
	}
}

func readSessionFile(tb testing.TB, session *gbruntime.Session, name string) string {
	tb.Helper()
	file, err := session.FileSystem().Open(context.Background(), name)
	if err != nil {
		tb.Fatalf("Open(%s) error = %v", name, err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(file)
	if err != nil {
		tb.Fatalf("ReadAll(%s) error = %v", name, err)
	}
	return string(data)
}

func TestI18nScanReportsAndWritesThroughSessionFS(t *testing.T) {
	t.Parallel()
	session := newSession(t)
	writeSessionFile(t, session, "/work/ui/index.html", `<body>{{ $t('b.key') }}{{ $t('a.key') }}{{ $t('_reserved') }}</body>`)
	writeSessionFile(t, session, "/work/ui/langs.json", `{"zh-CN":{"b.key":"乙","_reserved":"保留"},"en-US":{"b.key":"B"}}`)

	res := exec(t, session, "cd /work && vhtml i18n scan -ui ui")
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0; stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	if !strings.Contains(res.Stdout, "缺失 1 个 key") || !strings.Contains(res.Stdout, "a.key") {
		t.Fatalf("stdout = %q, want missing a.key report", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "vhtml i18n add -json") {
		t.Fatalf("stdout = %q, want add suggestion", res.Stdout)
	}

	body := readSessionFile(t, session, "/work/ui/langs.json")
	if !strings.Contains(body, "\"b.key\"") || !strings.Contains(body, "\"_reserved\"") {
		t.Fatalf("langs.json = %q, want existing + reserved keys kept", body)
	}
	if !strings.HasPrefix(body, "{\n  \"zh-CN\"") {
		t.Fatalf("langs.json = %q, want default language first (rewritten through session FS)", body)
	}
}

func TestI18nAddFromJSONFlagAndStdin(t *testing.T) {
	t.Parallel()
	session := newSession(t)
	writeSessionFile(t, session, "/work/ui/langs.json", `{"zh-CN":{},"en-US":{}}`)

	fromFlag := exec(t, session, `cd /work && vhtml i18n add -ui ui -json '{"zh-CN":{"k":"值"}}'`)
	if fromFlag.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0; stdout=%q stderr=%q", fromFlag.ExitCode, fromFlag.Stdout, fromFlag.Stderr)
	}
	if !strings.Contains(fromFlag.Stdout, "已添加/更新 1 条翻译") {
		t.Fatalf("stdout = %q", fromFlag.Stdout)
	}
	if body := readSessionFile(t, session, "/work/ui/langs.json"); !strings.Contains(body, `"k": "值"`) {
		t.Fatalf("langs.json = %q, want zh-CN k written", body)
	}

	fromStdin := exec(t, session, `cd /work && echo '{"en-US":{"k":"v"}}' | vhtml i18n add -ui ui`)
	if fromStdin.ExitCode != 0 {
		t.Fatalf("stdin ExitCode = %d, want 0; stdout=%q stderr=%q", fromStdin.ExitCode, fromStdin.Stdout, fromStdin.Stderr)
	}
	if body := readSessionFile(t, session, "/work/ui/langs.json"); !strings.Contains(body, `"k": "v"`) {
		t.Fatalf("langs.json = %q, want en-US k written from stdin", body)
	}
}

func TestI18nRejectsBadInvocations(t *testing.T) {
	t.Parallel()
	session := newSession(t)
	for _, script := range []string{
		"vhtml i18n",
		"vhtml i18n scan --nope ui",
		"vhtml i18n add -ui",
		"vhtml i18n add -ui ui",
		`vhtml i18n add --dry-run -json '{"zh-CN":{"k":"v"}}'`,
	} {
		res := exec(t, session, script)
		if res.ExitCode != 2 {
			t.Fatalf("%s: ExitCode = %d, want 2; stdout=%q stderr=%q", script, res.ExitCode, res.Stdout, res.Stderr)
		}
		if res.Stderr == "" {
			t.Fatalf("%s: stderr empty, want diagnostic", script)
		}
	}
}

func TestI18nScanDryRunLeavesSessionFSUntouched(t *testing.T) {
	t.Parallel()
	session := newSession(t)
	writeSessionFile(t, session, "/work/ui/index.html", `<body>{{ $t('a') }}{{ $t('b') }}</body>`)
	writeSessionFile(t, session, "/work/ui/langs.json", `{"zh-CN":{"a":"甲"},"en-US":{}}`)
	before := readSessionFile(t, session, "/work/ui/langs.json")

	res := exec(t, session, "cd /work && vhtml i18n scan -ui ui --dry-run")
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0; stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	if !strings.Contains(res.Stdout, "缺失 1 个 key") {
		t.Fatalf("stdout = %q, want missing-key report", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "dry-run：未写回 ui/langs.json") {
		t.Fatalf("stdout = %q, want dry-run notice", res.Stdout)
	}
	if after := readSessionFile(t, session, "/work/ui/langs.json"); after != before {
		t.Fatalf("dry-run modified langs.json:\nbefore=%q\nafter =%q", before, after)
	}
}
