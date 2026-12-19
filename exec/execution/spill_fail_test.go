package execution

// spill_fail_test.go 锁定三项回归：
//  1. LogPair.Completed 在 read 未配置（字面量/零值构造）时回落 os.Open；
//  2. LogSpiller.Size 自身累计——Spill 后 Close 前即可用（vfs 暂存句柄
//     Close 前尚未发布，Stat 必然 not-exist）；
//  3. 落盘写失败必须 Abort/清理，绝不 Close 发布半截日志。

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/veypi/vfs"
)

// errSinkWrite 模拟落盘目标写失败。
var errSinkWrite = errors.New("sink write failed")

// failSink 前 failAfter 次写成功，之后失败；Close/Abort 委托底层 sink
// 并记录走了哪条路（Close 会发布半截内容，Abort 不会）。
type failSink struct {
	sink      logSink
	failAfter int
	writes    int
	aborted   bool
	closed    bool
}

func (s *failSink) Write(p []byte) (int, error) {
	if s.writes >= s.failAfter {
		return 0, errSinkWrite
	}
	s.writes++
	return s.sink.Write(p)
}

func (s *failSink) Close() error {
	s.closed = true
	return s.sink.Close()
}

func (s *failSink) Abort() error {
	s.aborted = true
	return s.sink.Abort()
}

// --- 1. LogPair.Completed 的 os 回落 ---

// LogPair 以字面量构造（无 read 入口）时，Completed 的全量恢复必须回落
// os.Open，而不是 nil 指针 panic。
func TestLogPairCompletedFallsBackToOSRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outPath, errPath := filepath.Join(dir, "stdout.log"), filepath.Join(dir, "stderr.log")
	stdout := NewLogSpiller(outPath, 4)
	stderr := NewLogSpiller(errPath, 4)
	if _, err := stdout.Write([]byte("full output")); err != nil {
		t.Fatal(err)
	}
	if _, err := stderr.Write([]byte("diagnostic")); err != nil {
		t.Fatal(err)
	}
	// 字面量构造：read 入口未设置。
	pair := &LogPair{Stdout: stdout, Stderr: stderr, OutPath: outPath, ErrPath: errPath}
	res := &ExecResult{ExitCode: 3, Stdout: "full", Stderr: "diag", StdoutTruncated: true, StderrTruncated: true}
	snap := pair.CloseResult(res)
	if snap.Err != nil {
		t.Fatal(snap.Err)
	}
	attrs := map[string]string{"action": "exec", "output": outPath, "error_output": errPath}
	got, err := pair.Completed(res, attrs, true, snap)
	if err != nil {
		t.Fatalf("Completed must not panic and must restore: %v", err)
	}
	if got.Content != "full output" || got.Attrs["stderr"] != "diagnostic" {
		t.Fatalf("restored response = %+v", got)
	}
}

// 零值 LogPair 走到读回时同样回落 os.Open（缺文件 = 明确错误，不是 panic）。
func TestLogPairZeroValueCompletedFallsBackToOSRead(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing.log")
	pair := &LogPair{OutPath: missing, ErrPath: missing}
	res := &ExecResult{Stdout: "prefix", StdoutTruncated: true}
	attrs := map[string]string{"action": "exec", "output": missing, "error_output": missing}
	got, err := pair.Completed(res, attrs, true, LogSnapshot{StdoutBytes: 10})
	if err == nil {
		t.Fatalf("missing log must fail explicitly: %+v", got)
	}
	if got.Content != "" || got.Attrs["stderr"] != "" {
		t.Fatalf("failure must not carry partial payload: %+v", got)
	}
}

// --- 2. Size 自身累计 ---

// Spill 后、Close 前，Size 必须可用（os 与 vfs 同语义）。
func TestLogSpillerSizeAvailableAfterSpillBeforeClose(t *testing.T) {
	t.Parallel()
	t.Run("os", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "x.log")
		s := NewLogSpiller(path, 16)
		payload := strings.Repeat("a", 100)
		if _, err := s.Write([]byte(payload)); err != nil {
			t.Fatal(err)
		}
		if !s.Spilled() {
			t.Fatal("overflow must spill")
		}
		n, err := s.Size()
		if err != nil || n != int64(len(payload)) {
			t.Fatalf("size before close = %d, %v", n, err)
		}
	})
	t.Run("vfs", func(t *testing.T) {
		t.Parallel()
		fsys := newTestVFS(t)
		p := "/u/u1/.exec/size.log"
		s := NewLogSpillerFS(fsys, p, 16)
		payload := strings.Repeat("a", 100)
		if _, err := s.Write([]byte(payload)); err != nil {
			t.Fatal(err)
		}
		if !s.Spilled() {
			t.Fatal("overflow must spill")
		}
		// vfs 暂存句柄 Close 前未发布：Stat 必然 not-exist，Size 不得依赖它。
		if _, err := fsys.Stat(p); !errors.Is(err, vfs.ErrNotExist) {
			t.Fatalf("staged file must not be published before close: %v", err)
		}
		n, err := s.Size()
		if err != nil || n != int64(len(payload)) {
			t.Fatalf("size before close = %d, %v", n, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		data, err := fsys.ReadFile(p)
		if err != nil || string(data) != payload {
			t.Fatalf("log = %q, %v", data, err)
		}
	})
}

// --- 3. 写失败必须 Abort/清理 ---

// 首次缓冲刷入失败：必须 Abort（丢弃），绝不 Close 发布半截内容。
func TestLogSpillerFlushFailureAbortsWithoutPublishing(t *testing.T) {
	t.Parallel()
	t.Run("os", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "x.log")
		s := NewLogSpiller(path, 16)
		var used *failSink
		base := s.open
		s.open = func(p string) (logSink, error) {
			sink, err := base(p)
			if err != nil {
				return nil, err
			}
			used = &failSink{sink: sink, failAfter: 0} // 首次写即失败
			return used, nil
		}
		if _, err := s.Write([]byte(strings.Repeat("b", 40))); err == nil {
			t.Fatal("flush failure must surface")
		}
		if err := s.Close(); err == nil {
			t.Fatal("close must surface the sticky error")
		}
		if used == nil || !used.aborted || used.closed {
			t.Fatalf("flush failure must abort the sink, not close it: %+v", used)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("partial log must not remain on disk: %v", err)
		}
	})
	t.Run("vfs", func(t *testing.T) {
		t.Parallel()
		fsys := newTestVFS(t)
		p := "/u/u1/.exec/flush-fail.log"
		s := NewLogSpillerFS(fsys, p, 16)
		var used *failSink
		base := s.open
		s.open = func(path string) (logSink, error) {
			sink, err := base(path)
			if err != nil {
				return nil, err
			}
			used = &failSink{sink: sink, failAfter: 0}
			return used, nil
		}
		if _, err := s.Write([]byte(strings.Repeat("b", 40))); err == nil {
			t.Fatal("flush failure must surface")
		}
		if err := s.Close(); err == nil {
			t.Fatal("close must surface the sticky error")
		}
		if used == nil || !used.aborted || used.closed {
			t.Fatalf("flush failure must abort the staged file, not close it: %+v", used)
		}
		if _, err := fsys.Stat(p); !errors.Is(err, vfs.ErrNotExist) {
			t.Fatalf("partial log must not be published: %v", err)
		}
	})
}

// 落盘后的后续写失败：同样必须 Abort，Close 不得发布已写的半截内容。
func TestLogSpillerLaterWriteFailureAbortsWithoutPublishing(t *testing.T) {
	t.Parallel()
	t.Run("os", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "x.log")
		s := NewLogSpiller(path, 16)
		var used *failSink
		base := s.open
		s.open = func(p string) (logSink, error) {
			sink, err := base(p)
			if err != nil {
				return nil, err
			}
			used = &failSink{sink: sink, failAfter: 1} // 刷入成功，后续写失败
			return used, nil
		}
		if _, err := s.Write([]byte(strings.Repeat("c", 40))); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Write([]byte("tail")); err == nil {
			t.Fatal("write failure must surface")
		}
		if err := s.Close(); err == nil {
			t.Fatal("close must surface the sticky error")
		}
		if used == nil || !used.aborted || used.closed {
			t.Fatalf("write failure must abort the sink, not close it: %+v", used)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("partial log must not remain on disk: %v", err)
		}
	})
	t.Run("vfs", func(t *testing.T) {
		t.Parallel()
		fsys := newTestVFS(t)
		p := "/u/u1/.exec/later-fail.log"
		s := NewLogSpillerFS(fsys, p, 16)
		var used *failSink
		base := s.open
		s.open = func(path string) (logSink, error) {
			sink, err := base(path)
			if err != nil {
				return nil, err
			}
			used = &failSink{sink: sink, failAfter: 1}
			return used, nil
		}
		if _, err := s.Write([]byte(strings.Repeat("c", 40))); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Write([]byte("tail")); err == nil {
			t.Fatal("write failure must surface")
		}
		if err := s.Close(); err == nil {
			t.Fatal("close must surface the sticky error")
		}
		if used == nil || !used.aborted || used.closed {
			t.Fatalf("write failure must abort the staged file, not close it: %+v", used)
		}
		if _, err := fsys.Stat(p); !errors.Is(err, vfs.ErrNotExist) {
			t.Fatalf("partial log must not be published: %v", err)
		}
	})
}

// 写失败后不得再发布内容：后续写与 Spill 都必须粘性失败。
func TestLogSpillerWriteFailureBlocksLaterPublish(t *testing.T) {
	t.Parallel()
	fsys := newTestVFS(t)
	p := "/u/u1/.exec/sticky.log"
	s := NewLogSpillerFS(fsys, p, 16)
	base := s.open
	s.open = func(path string) (logSink, error) {
		sink, err := base(path)
		if err != nil {
			return nil, err
		}
		return &failSink{sink: sink, failAfter: 1}, nil
	}
	if _, err := s.Write([]byte(strings.Repeat("d", 40))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write([]byte("tail")); err == nil {
		t.Fatal("write failure must surface")
	}
	if _, err := s.Write([]byte("more")); err == nil {
		t.Fatal("sticky error must fail subsequent writes")
	}
	if err := s.Spill(); err == nil {
		t.Fatal("sticky error must fail forced spill")
	}
	if err := s.Close(); err == nil {
		t.Fatal("sticky error must fail close")
	}
	if _, err := fsys.Stat(p); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("partial log must not be published: %v", err)
	}
}
