package execution

import (
	"io"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// TextOutput adapts human-readable child-process output for Pod logs and tool
// results. Windows legacy code-page output is transcoded line by line; protocol
// and binary streams must not use this adapter. The flush function only closes
// the adapter, never the caller-owned writer.
func TextOutput(w io.Writer) (io.Writer, func() error) {
	if w == nil || runtime.GOOS != "windows" {
		return w, func() error { return nil }
	}
	adapter := &windowsOutputWriter{w: w}
	return adapter, adapter.Close
}

// windowsOutputWriter preserves valid UTF-8 lines and decodes other lines as
// GBK, matching Chinese Windows cmd/PowerShell and mixed-output tools.
type windowsOutputWriter struct {
	mu  sync.Mutex
	w   io.Writer
	buf []byte
}

func (o *windowsOutputWriter) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	start := 0
	for i, b := range p {
		if b == '\n' {
			o.flushLine(p[start : i+1])
			start = i + 1
		}
	}
	if start < len(p) {
		o.buf = append(o.buf, p[start:]...)
	}
	return len(p), nil
}

// Close flushes an unterminated final line without closing the caller writer.
func (o *windowsOutputWriter) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.buf) > 0 {
		line := o.buf
		o.buf = nil
		if _, err := o.w.Write(transcodeLine(line)); err != nil {
			return err
		}
	}
	return nil
}

func (o *windowsOutputWriter) flushLine(line []byte) {
	if len(o.buf) > 0 {
		line = append(o.buf, line...)
		o.buf = o.buf[:0]
	}
	// Text logs are best-effort, matching the previous Pod output behavior.
	_, _ = o.w.Write(transcodeLine(line))
}

func transcodeLine(line []byte) []byte {
	if utf8.Valid(line) {
		return line
	}
	decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(line)
	if err == nil {
		return decoded
	}
	return []byte(strings.ToValidUTF8(string(line), "\uFFFD"))
}
