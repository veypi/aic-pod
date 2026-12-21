package fsx

// image_test.go — read 图片的完整性校验（2026-12-21）：
// 损坏/截断的图片不得被当成图片投给模型（上游会回 invalid image 400，
// 坏图还会留在会话上下文里反复毒化后续每一轮）。

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/veypi/vfs"
)

func writePNG(t *testing.T, env *Env, path string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 30))
	for y := 0; y < 30; y++ {
		for x := 0; x < 40; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 5), uint8(y * 7), 90, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	if err := env.FS.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestReadRejectsCorruptedImage(t *testing.T) {
	back, err := vfs.Open(context.Background(), vfs.Config{Backend: vfs.BackendLocal, Local: vfs.LocalConfig{Root: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { back.Close() })
	env := &Env{FS: back, Workdir: "/"}

	full := writePNG(t, env, "/ok.png")
	if err := env.FS.WriteFile("/broken.png", full[:len(full)-20], 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := RunFS(context.Background(), env, json.RawMessage(`{"action":"read","path":"/ok.png"}`))
	if err != nil {
		t.Fatalf("完整图片应可读: %v", err)
	}
	if res.Attrs["image_path"] == "" {
		t.Fatalf("完整图片应给出 image_path: %+v", res.Attrs)
	}

	res, err = RunFS(context.Background(), env, json.RawMessage(`{"action":"read","path":"/broken.png"}`))
	if err == nil {
		t.Fatalf("截断图片应报错而不是当图片返回: %+v", res)
	}
	if !bytes.Contains([]byte(err.Error()), []byte("not a decodable image")) {
		t.Fatalf("错误信息应说明图片不可解码: %v", err)
	}
}
