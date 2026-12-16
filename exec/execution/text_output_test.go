package execution

import (
	"bytes"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func gbkText(t *testing.T, s string) []byte {
	t.Helper()
	b, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("gbk encode %q: %v", s, err)
	}
	return b
}

func TestWindowsOutputWriterUTF8Passthrough(t *testing.T) {
	var buf bytes.Buffer
	w := &windowsOutputWriter{w: &buf}
	_, _ = w.Write([]byte("Version: 2.0\nDistributionName: Ubuntu\n"))
	_ = w.Close()
	want := "Version: 2.0\nDistributionName: Ubuntu\n"
	if buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}
}

func TestWindowsOutputWriterGBK(t *testing.T) {
	raw := gbkText(t, "找不到“nvm”的有效路径。\n所在位置 行:1 字符: 61\n")
	var buf bytes.Buffer
	w := &windowsOutputWriter{w: &buf}
	_, _ = w.Write(raw)
	_ = w.Close()
	want := "找不到“nvm”的有效路径。\n所在位置 行:1 字符: 61\n"
	if buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}
}

func TestWindowsOutputWriterMixedLines(t *testing.T) {
	var buf bytes.Buffer
	w := &windowsOutputWriter{w: &buf}
	_, _ = w.Write([]byte("C:\\node\\node.exe\n"))
	_, _ = w.Write(gbkText(t, "信息: 无法找到文件。\n"))
	_ = w.Close()
	want := "C:\\node\\node.exe\n信息: 无法找到文件。\n"
	if buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}
}

func TestWindowsOutputWriterChunkBoundary(t *testing.T) {
	raw := gbkText(t, "信息: 无法找到文件。\n")
	var buf bytes.Buffer
	w := &windowsOutputWriter{w: &buf}
	half := len(raw) / 2
	_, _ = w.Write(raw[:half])
	_, _ = w.Write(raw[half:])
	_ = w.Close()
	want := "信息: 无法找到文件。\n"
	if buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}
}

func TestWindowsOutputWriterNoTrailingNewline(t *testing.T) {
	raw := gbkText(t, "信息: 无法找到文件。")
	var buf bytes.Buffer
	w := &windowsOutputWriter{w: &buf}
	_, _ = w.Write(raw)
	_ = w.Close()
	want := "信息: 无法找到文件。"
	if buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}
}

func TestTranscodeLineInvalidFallback(t *testing.T) {
	got := string(transcodeLine([]byte{'a', 0xff, 'b'}))
	if strings.ContainsRune(got, 0xff) {
		t.Fatalf("invalid bytes not replaced: %q", got)
	}
}
