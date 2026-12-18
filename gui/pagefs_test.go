package gui

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestStorage(t *testing.T) *pageStorage {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("USERPROFILE", dir) // windows 上 os.UserHomeDir 取 USERPROFILE
	p, err := newPageStorage()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func args(v ...any) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(v))
	for _, x := range v {
		b, err := json.Marshal(x)
		if err != nil {
			panic(err)
		}
		out = append(out, b)
	}
	return out
}

func kindOf(t *testing.T, v any) string {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("stat result is %T", v)
	}
	kind, _ := m["kind"].(string)
	return kind
}

func TestPageStorageRoundTrip(t *testing.T) {
	p := newTestStorage(t)
	if _, err := p.call("mkdir", args("/a/b")); err != nil {
		t.Fatal(err)
	}
	if st, err := p.call("stat", args("/a/b")); err != nil || kindOf(t, st) != "directory" {
		t.Fatalf("stat dir = %v, %v", st, err)
	}
	// 不存在是 none，不是错误
	if st, err := p.call("stat", args("/a/nope")); err != nil || kindOf(t, st) != "none" {
		t.Fatalf("stat missing = %v, %v", st, err)
	}

	// 写：begin → chunk → commit（原子替换）
	began, err := p.call("begin_write", args("/a/b/f.txt"))
	if err != nil {
		t.Fatal(err)
	}
	id := began.(map[string]any)["id"].(string)
	if _, err := p.call("write_chunk", args(id, base64.StdEncoding.EncodeToString([]byte("hello")))); err != nil {
		t.Fatal(err)
	}
	if _, err := p.call("commit_write", args(id)); err != nil {
		t.Fatal(err)
	}
	st, err := p.call("stat", args("/a/b/f.txt"))
	if err != nil || kindOf(t, st) != "file" || st.(map[string]any)["size"].(int64) != 5 {
		t.Fatalf("stat file = %v, %v", st, err)
	}

	chunk, err := p.call("read_chunk", args("/a/b/f.txt", 1, 3))
	if err != nil {
		t.Fatal(err)
	}
	m := chunk.(map[string]any)
	if m["data"].(string) != base64.StdEncoding.EncodeToString([]byte("ell")) || m["size"].(int64) != 5 {
		t.Fatalf("read_chunk = %+v", m)
	}

	list, err := p.call("list", args("/a/b"))
	if err != nil {
		t.Fatal(err)
	}
	items := list.(map[string]any)["items"].([]map[string]any)
	if len(items) != 1 || items[0]["name"] != "f.txt" || items[0]["kind"] != "file" {
		t.Fatalf("list = %+v", items)
	}

	if _, err := p.call("remove", args("/a/b/f.txt")); err != nil {
		t.Fatal(err)
	}
	if st, _ := p.call("stat", args("/a/b/f.txt")); kindOf(t, st) != "none" {
		t.Fatalf("removed file still there: %v", st)
	}

	if _, err := p.call("create_file", args("/a/c.txt")); err != nil {
		t.Fatal(err)
	}
	if st, _ := p.call("stat", args("/a/c.txt")); kindOf(t, st) != "file" {
		t.Fatalf("create_file = %v", st)
	}
	if _, err := p.call("create_file", args("/a")); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("create_file on dir = %v, want is a directory", err)
	}
	if _, err := p.call("remove", args("/")); err == nil {
		t.Fatal("removing the storage root must be refused")
	}
}

func TestPageStorageRejectsBadPaths(t *testing.T) {
	p := newTestStorage(t)
	for _, bad := range []string{"", "a/b", "relative", "/a/../x", "/./x", "/a/../../x"} {
		if _, err := p.call("stat", args(bad)); err == nil {
			t.Fatalf("path %q must be rejected", bad)
		}
	}
	if _, err := p.call("stat", args(42)); err == nil {
		t.Fatal("non-string path must be rejected")
	}
	if _, err := p.call("stat", nil); err == nil {
		t.Fatal("missing path must be rejected")
	}
	if _, err := p.call("nope", args("/")); err == nil {
		t.Fatal("unknown method must be rejected")
	}
}

func TestPageStorageSymlinkConfinement(t *testing.T) {
	p := newTestStorage(t)
	if err := os.MkdirAll(p.root, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(p.root, "link")); err != nil {
		t.Skip("symlinks unavailable")
	}
	for _, call := range []struct {
		method string
		arg    string
	}{{"stat", "/link/secret.txt"}, {"list", "/link"}, {"mkdir", "/link/sub"}} {
		if _, err := p.call(call.method, args(call.arg)); err == nil || !strings.Contains(err.Error(), "escapes") {
			t.Fatalf("%s %s = %v, want escapes storage root", call.method, call.arg, err)
		}
	}
	// 根内的符号链接照常可用
	inside := filepath.Join(p.root, "real")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inside, filepath.Join(p.root, "alias")); err != nil {
		t.Fatal(err)
	}
	if st, err := p.call("stat", args("/alias")); err != nil || kindOf(t, st) != "directory" {
		t.Fatalf("stat alias = %v, %v", st, err)
	}
}

func TestPageStorageWriteSessions(t *testing.T) {
	p := newTestStorage(t)
	if _, err := p.call("write_chunk", args("nope", "AAAA")); err == nil {
		t.Fatal("unknown write session must be rejected")
	}
	if _, err := p.call("commit_write", args("nope")); err == nil {
		t.Fatal("unknown commit must be rejected")
	}
	if _, err := p.call("abort_write", args("nope")); err != nil {
		t.Fatalf("aborting an unknown session is a no-op: %v", err)
	}

	began, err := p.call("begin_write", args("/f.txt"))
	if err != nil {
		t.Fatal(err)
	}
	id := began.(map[string]any)["id"].(string)
	for _, bad := range []string{"not base64!", "AA\n", "AAA"} {
		if _, err := p.call("write_chunk", args(id, bad)); err == nil {
			t.Fatalf("chunk %q must be rejected", bad)
		}
	}
	big := base64.StdEncoding.EncodeToString(make([]byte, pageChunkSize+1))
	if _, err := p.call("write_chunk", args(id, big)); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized chunk = %v, want too large", err)
	}
	if _, err := p.call("abort_write", args(id)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.call("commit_write", args(id)); err == nil {
		t.Fatal("aborted session must not commit")
	}
	if st, _ := p.call("stat", args("/f.txt")); kindOf(t, st) != "none" {
		t.Fatal("aborted write must leave no file")
	}

	// close 放弃未提交的写入并清掉临时文件
	began, err = p.call("begin_write", args("/g.txt"))
	if err != nil {
		t.Fatal(err)
	}
	p.close()
	if _, err := p.call("commit_write", args(began.(map[string]any)["id"].(string))); err == nil {
		t.Fatal("closed storage must not commit")
	}
	entries, err := os.ReadDir(p.root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}
