package execution

// spill.go 是 exec 日志的惰性落盘 writer（cloud/host 接入层共用）。
//
// 语义（2026-10-07 用户裁定）：输出先留在内存缓冲，仅在两种情况下创建
// 日志文件——
//   - 溢出：缓冲超过 capBytes（对齐引擎采集上限 MaxStdoutBytes/
//     MaxStderrBytes；引擎采集截断 ⟹ 必已溢出落盘，tee 在采集截断后仍
//     继续写 writer，文件始终是全量）；
//   - 强制：调用方 Spill()——执行晚于响应返回（转后台/前台等待超时/断连
//     保留/容量取消）或同步完成时行预览截断（全量在内存，补建文件）。
//
// 同步完成且未截断的执行不产生任何文件：attrs 不挂 output/error_output
//（有路径 ⟺ 有更多内容）。执行可能晚于响应返回，Write 与 Spill/Close
// 并发安全。落盘失败是明确错误（Err() 非空，不静默降级）。
//
// 落盘目标两种：host 落真实文件（NewLogSpiller）；cloud 落 vfs.FS
//（NewLogSpillerFS——日志进虚拟文件系统，经 fs 工具续读；后端可换 PG+S3）。
//
// 分层：本类型只是 io.Writer 工具——不命名、不决定何时落盘（路径与
// 时机都归调用方）；引擎经 ExecRequest.Stdout/Stderr 只写。

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"sync"

	"github.com/veypi/vfs"
)

// logSink 是落盘目标的最小面：写 + 关闭（os 文件关闭 / vfs 暂存句柄发布）
// + 中止（丢弃半截内容，绝不发布）。
type logSink interface {
	io.Writer
	Close() error
	// Abort 丢弃已写入内容且不发布（写失败路径的清理出口）。
	Abort() error
}

// osSink 落真实文件（host）。
type osSink struct {
	f    *os.File
	path string
}

func (s *osSink) Write(p []byte) (int, error) { return s.f.Write(p) }

// Close 正常关闭；关闭失败即视为未完成——删除半截文件，不留残缺日志。
func (s *osSink) Close() error {
	if err := s.f.Close(); err != nil {
		_ = os.Remove(s.path)
		return err
	}
	return nil
}

// Abort 关闭并删除半截文件（写失败路径）。
func (s *osSink) Abort() error {
	err := s.f.Close()
	if rmErr := os.Remove(s.path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		err = errors.Join(err, rmErr)
	}
	return err
}

// vfsSink 落 vfs 暂存句柄（cloud）：Close 才发布，读者不见半截内容。
type vfsSink struct{ h vfs.StagedFile }

func (s *vfsSink) Write(p []byte) (int, error) { return s.h.Write(p) }
func (s *vfsSink) Close() error                { return s.h.Close() }

// Abort 丢弃暂存内容（不发布半截日志）。
func (s *vfsSink) Abort() error { return s.h.Abort() }

// openOSSink 建真实文件（含父目录）。
func openOSSink(p string) (logSink, error) {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	return &osSink{f: f, path: p}, nil
}

// openVFSSink 建 vfs 暂存句柄（含父目录；虚拟路径 slash 分隔）。
func openVFSSink(fsys vfs.FS) func(string) (logSink, error) {
	return func(p string) (logSink, error) {
		if err := fsys.MkdirAll(path.Dir(p), 0o700); err != nil {
			return nil, err
		}
		h, err := fsys.CreateContext(context.Background(), p, vfs.WriteOptions{Perm: 0o600})
		if err != nil {
			return nil, err
		}
		return &vfsSink{h: h}, nil
	}
}

// LogSpiller 惰性落盘 writer：缓冲 ≤capBytes 的输出，溢出或强制时建文件
// 并刷入缓冲前缀，之后直写文件。
type LogSpiller struct {
	path     string
	capBytes int
	open     func(string) (logSink, error)

	mu      sync.Mutex
	buf     []byte // 未落盘前缀（spilled 后恒 nil）
	sink    logSink
	written int64 // 本流已接收的字节数（缓冲 + 已写入落盘目标）
	spilled bool
	closed  bool  // 执行实际结束（Close 后仍可 Spill 补建文件）
	err     error // 首次落盘/写入/关闭失败（粘性）
}

// NewLogSpiller 返回以 path 为落盘目标（真实文件）的 writer；capBytes 为内存
// 缓冲上限（超过即溢出落盘）。构造不触碰文件系统。
func NewLogSpiller(path string, capBytes int) *LogSpiller {
	return &LogSpiller{
		path:     path,
		capBytes: capBytes,
		open:     openOSSink,
	}
}

// NewLogSpillerFS 返回以 vfs 虚拟路径为落盘目标的 writer（cloud）。
func NewLogSpillerFS(fsys vfs.FS, path string, capBytes int) *LogSpiller {
	return &LogSpiller{
		path:     path,
		capBytes: capBytes,
		open:     openVFSSink(fsys),
	}
}

// Write 实现 io.Writer（引擎 tee 的写入端）。
func (s *LogSpiller) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, s.err
	}
	if s.spilled {
		if s.sink == nil {
			// Close 后不应再有写（执行已结束）；防御性拒绝。
			return 0, os.ErrClosed
		}
		return s.writeSink(p)
	}
	if len(s.buf)+len(p) > s.capBytes {
		if err := s.spillLocked(); err != nil {
			return 0, err
		}
		return s.writeSink(p)
	}
	s.buf = append(s.buf, p...)
	s.written += int64(len(p))
	return len(p), nil
}

// writeSink 直写落盘目标：写失败即中止并丢弃已写内容（绝不发布半截日志）。
func (s *LogSpiller) writeSink(p []byte) (int, error) {
	n, err := s.sink.Write(p)
	s.written += int64(n)
	if err != nil {
		s.err = err
		if abortErr := s.sink.Abort(); abortErr != nil {
			s.err = errors.Join(s.err, abortErr)
		}
		s.sink = nil
		return n, err
	}
	return n, nil
}

// Spill 强制落盘：创建文件（含父目录）并刷入已缓冲前缀，后续 Write 直写
// 文件。幂等；执行已结束（Close 后）调用同样有效——写完即关。
func (s *LogSpiller) Spill() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if !s.spilled {
		if err := s.spillLocked(); err != nil {
			return err
		}
	}
	if s.closed && s.sink != nil {
		s.finishSink()
	}
	return s.err
}

// finishSink 收口落盘目标：已有错则中止丢弃（不发布半截内容），无错才正常
// 关闭发布。
func (s *LogSpiller) finishSink() {
	if s.sink == nil {
		return
	}
	sink := s.sink
	s.sink = nil
	if s.err != nil {
		if err := sink.Abort(); err != nil {
			s.err = errors.Join(s.err, err)
		}
		return
	}
	if err := sink.Close(); err != nil {
		s.err = errors.Join(s.err, err)
	}
}

func (s *LogSpiller) spillLocked() error {
	sink, err := s.open(s.path)
	if err != nil {
		s.err = err
		return err
	}
	if len(s.buf) > 0 {
		if _, err := sink.Write(s.buf); err != nil {
			// 首次缓冲刷入失败：中止并丢弃，绝不 Close 发布半截内容。
			s.err = err
			if abortErr := sink.Abort(); abortErr != nil {
				s.err = errors.Join(s.err, abortErr)
			}
			return err
		}
		s.buf = nil
	}
	s.sink = sink
	s.spilled = true
	return nil
}

// Spilled 报告文件是否已落盘且可用（落盘失败 = false + Err 非空）。
func (s *LogSpiller) Spilled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spilled && s.err == nil
}

// Err 返回首个落盘/写入/关闭错误（无 = nil）。
func (s *LogSpiller) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Size 返回本流已接收的字节数（缓冲 + 已写入落盘目标）：自身累计，不查落盘
// 目标——vfs 暂存句柄在 Close 前尚未发布，Stat 必然 not-exist；自累计也让
// Spill 后 Close 前的 Size 始终可用。供截断流的全量恢复前置校验。
func (s *LogSpiller) Size() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, s.err
	}
	return s.written, nil
}

// Close 在执行实际结束时调用一次：关闭已创建文件；未落盘的缓冲保留
// （调用方在同步完成后仍可 Spill 补建文件）。幂等。
func (s *LogSpiller) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.err
	}
	s.closed = true
	s.finishSink()
	// 未落盘的缓冲保留：同步完成的行预览截断收口在 Close 之后 Spill 补建
	// 文件（spillLocked 刷入缓冲后置 nil，正常路径随后由 GC 回收）。
	return s.err
}
