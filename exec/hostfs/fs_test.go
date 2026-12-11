//go:build darwin || linux || windows

package hostfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/veypi/aic-pod/core/protocol"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	fs     *FS
	store  *Bytes
	root   string
	caller protocol.Caller
	owner  string
	count  int
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{root: t.TempDir()}
	var err error
	f.store, err = NewBytes(BytesConfig{TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	f.fs, err = New(Config{Roots: []Root{{ID: "home", Name: "Home", Path: f.root, Default: true}}, Bytes: f.store, Check: func(_ context.Context, _ Call, path string, _ bool) error {
		if strings.Contains(filepath.Base(path), "denied") {
			return protocol.FSFail("permission_denied", "Denied by local policy")
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	f.caller = protocol.Caller{Subject: "owner", ConnectionID: "test", ExpiresAt: time.Now().Add(time.Hour)}
	f.owner = Owner(f.caller)
	t.Cleanup(func() {
		f.fs.Close()
		f.store.Close()
	})
	return f
}
func loc(parts ...string) protocol.FSPath {
	if parts == nil {
		parts = []string{}
	}
	return protocol.FSPath{RootID: "home", Segments: parts}
}
func (f *fixture) call(t *testing.T, method string, args any) outcome {
	t.Helper()
	raw, _ := json.Marshal(args)
	result, err := f.fs.Run(context.Background(), Call{Caller: f.caller, Owner: f.owner, Command: "fs", Method: method, Args: raw})
	if err != nil {
		fault := protocol.AsFault(err)
		status := "failed"
		if fault.Code == "cancelled" {
			status = "cancelled"
		}
		return outcome{Status: status, Error: fault}
	}
	value, _ := json.Marshal(result)
	return outcome{Status: "succeeded", Value: value}
}

type outcome struct {
	Status string
	Error  *protocol.Fault
	Value  json.RawMessage
}

func value[T any](t *testing.T, op outcome) T {
	t.Helper()
	if op.Status != "succeeded" {
		t.Fatalf("operation failed: %+v", op)
	}
	var v T
	if err := json.Unmarshal(op.Value, &v); err != nil {
		t.Fatal(err)
	}
	return v
}
func (f *fixture) upload(t *testing.T, data []byte) protocol.FSResourceRef {
	t.Helper()
	size := int64(len(data))
	src, err := f.store.UploadFor(context.Background(), f.owner, f.owner, bytes.NewReader(data), &size, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return src.Ref
}
func TestRawContentSaveAndEmptyFiles(t *testing.T) {
	f := setup(t)
	data := append([]byte{0xef, 0xbb, 0xbf}, []byte(strings.Repeat("line\r\n", 1800)+"last line without newline")...)
	path := loc("note.txt")
	value[protocol.FSEntry](t, f.call(t, "write", writeArgs{Path: path, Source: f.upload(t, data), Condition: protocol.FSCondition{Absent: true}}))
	disk, err := os.ReadFile(filepath.Join(f.root, "note.txt"))
	if err != nil || !bytes.Equal(disk, data) {
		t.Fatal("saved bytes differ")
	}
	src := value[ByteSource](t, f.call(t, "read", pathArgs{Path: path}))
	var read bytes.Buffer
	if err = f.store.Copy(context.Background(), f.owner, src.Ref, 0, nil, &read); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, read.Bytes()) {
		t.Fatal("read changed line endings/BOM/long text")
	}
	next := f.upload(t, []byte{0, 255, 1, 0})
	value[protocol.FSEntry](t, f.call(t, "write", writeArgs{Path: path, Source: next, Condition: protocol.FSCondition{Any: true}}))
	if err = f.store.Copy(context.Background(), f.owner, src.Ref, 0, nil, &bytes.Buffer{}); err == nil {
		t.Fatal("old live source was not invalidated")
	}
	empty := value[protocol.FSEntry](t, f.call(t, "write", writeArgs{Path: loc("empty"), Source: f.upload(t, nil), Condition: protocol.FSCondition{Absent: true}}))
	if empty.Size == nil || *empty.Size != 0 {
		t.Fatal("empty file was lost")
	}
}
func TestContentHashConditionalSave(t *testing.T) {
	f := setup(t)
	path := loc("hash.txt")
	value[protocol.FSEntry](t, f.call(t, "write", writeArgs{Path: path, Source: f.upload(t, []byte("before")), Condition: protocol.FSCondition{Absent: true}}))
	sum := sha256.Sum256([]byte("before"))
	baseHash := "sha256:" + hex.EncodeToString(sum[:])

	// AI/其他后台写入不携带前端哈希；人的旧基准随后必须被拒绝。
	value[protocol.FSEntry](t, f.call(t, "write", writeArgs{Path: path, Source: f.upload(t, []byte("ai")), Condition: protocol.FSCondition{Any: true}}))
	stale := f.call(t, "write", writeArgs{Path: path, Source: f.upload(t, []byte("human")), Condition: protocol.FSCondition{Hash: baseHash}})
	if stale.Error == nil || stale.Error.Code != "file_hash_conflict" {
		t.Fatalf("stale content-hash save accepted: %+v", stale)
	}
	if disk, err := os.ReadFile(filepath.Join(f.root, "hash.txt")); err != nil || string(disk) != "ai" {
		t.Fatalf("stale save changed disk content to %q, %v", disk, err)
	}

	sum = sha256.Sum256([]byte("ai"))
	currentHash := "sha256:" + hex.EncodeToString(sum[:])
	value[protocol.FSEntry](t, f.call(t, "write", writeArgs{Path: path, Source: f.upload(t, []byte("human")), Condition: protocol.FSCondition{Hash: currentHash}}))
	if disk, err := os.ReadFile(filepath.Join(f.root, "hash.txt")); err != nil || string(disk) != "human" {
		t.Fatalf("matching hash was not saved: %q, %v", disk, err)
	}
}

func TestPathsPolicyAndLinks(t *testing.T) {
	f := setup(t)
	for _, path := range []protocol.FSPath{loc("..", "outside"), loc("a/b"), loc(""), {RootID: "unknown", Segments: []string{}}, loc("denied.txt")} {
		if op := f.call(t, "stat", pathArgs{Path: path}); op.Status == "succeeded" {
			t.Fatalf("accepted invalid path: %v", path)
		}
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.root, "link")); err != nil {
		t.Fatal(err)
	}
	if op := f.call(t, "read", pathArgs{Path: loc("link", "secret")}); op.Status == "succeeded" {
		t.Fatal("followed outside link")
	}
	if op := f.call(t, "write", writeArgs{Path: loc("denied.txt"), Source: f.upload(t, []byte("x")), Condition: protocol.FSCondition{Any: true}}); op.Error == nil || op.Error.Code != "permission_denied" {
		t.Fatalf("policy bypass: %+v", op)
	}
	if op := f.call(t, "write", writeArgs{Path: loc(), Source: f.upload(t, nil), Condition: protocol.FSCondition{Any: true}}); op.Status == "succeeded" {
		t.Fatal("root replace accepted")
	}
}
func TestDirectoryPagingMkdirAndNonRecursiveRemove(t *testing.T) {
	f := setup(t)
	for _, name := range []string{"a", "b", "c", ".hidden", "denied"} {
		if err := os.WriteFile(filepath.Join(f.root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	type page struct {
		Entries []protocol.FSEntry `json:"entries"`
		Next    string             `json:"next_cursor"`
	}
	first := value[page](t, f.call(t, "list", listArgs{Path: loc(), Limit: 2}))
	if len(first.Entries) != 2 || first.Entries[0].Name != "a" || first.Next == "" {
		t.Fatalf("bad page: %+v", first)
	}
	second := value[page](t, f.call(t, "list", listArgs{Path: loc(), Limit: 2, Cursor: first.Next}))
	if len(second.Entries) != 1 || second.Entries[0].Name != "c" {
		t.Fatalf("bad next page: %+v", second)
	}
	dir := value[protocol.FSEntry](t, f.call(t, "mkdir", mkdirArgs{Path: loc("empty-dir")}))
	if dir.Kind != "directory" {
		t.Fatal("empty directory not created")
	}
	changed := f.call(t, "list", listArgs{Path: loc(), Limit: 2, Cursor: first.Next})
	if changed.Error == nil || changed.Error.Code != "cursor_invalid" {
		t.Fatalf("stale cursor accepted: %+v", changed)
	}
	if op := f.call(t, "remove", removeArgs{Path: loc("empty-dir")}); op.Status != "succeeded" {
		t.Fatalf("remove empty directory: %+v", op)
	}
	if err := os.Mkdir(filepath.Join(f.root, "full"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "full", "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if op := f.call(t, "remove", removeArgs{Path: loc("full")}); op.Status == "succeeded" {
		t.Fatal("implicitly recursive remove")
	}
}
