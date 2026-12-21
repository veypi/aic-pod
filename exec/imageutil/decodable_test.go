package imageutil

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// testPNGBytes 生成一张可解码的 PNG。
func testPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 100, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestIsDecodable(t *testing.T) {
	full := testPNGBytes(t, 32, 24)

	t.Run("完整 PNG 可解码", func(t *testing.T) {
		if !IsDecodable(full, "image/png") {
			t.Fatal("完整 PNG 应可解码")
		}
	})

	t.Run("截断的 PNG 不可解码（文件头完好也拦得住）", func(t *testing.T) {
		truncated := full[:len(full)-20]
		// 只读头的 DecodeConfig 对截断文件依然成功——这正是旧实现漏掉的那一类。
		if _, _, err := image.DecodeConfig(bytes.NewReader(truncated)); err != nil {
			t.Fatalf("前提不成立：截断文件应当能读头，err=%v", err)
		}
		if IsDecodable(truncated, "image/png") {
			t.Fatal("截断的 PNG 不应被判为可解码")
		}
	})

	t.Run("非图片字节不可解码", func(t *testing.T) {
		if IsDecodable([]byte("hello, not an image"), "image/png") {
			t.Fatal("文本不应被判为可解码图片")
		}
		if IsDecodable(nil, "image/png") {
			t.Fatal("空数据不应被判为可解码图片")
		}
	})

	t.Run("webp 容器截断不可解码", func(t *testing.T) {
		webp := []byte("RIFF\x10\x00\x00\x00WEBPVP8 ")
		if IsDecodable(webp, "image/webp") {
			t.Fatal("截断的 webp 不应被判为可解码")
		}
		full := []byte("RIFF\x10\x00\x00\x00WEBPVP8 \x00\x00\x00\x00\x00\x00\x00\x00")
		if !IsDecodable(full, "image/webp") {
			t.Fatal("结构完整的 webp 应通过容器校验")
		}
	})

	t.Run("未知格式不判定", func(t *testing.T) {
		if IsDecodable(full, "image/svg+xml") {
			t.Fatal("svg 不在可投递格式内")
		}
	})
}
