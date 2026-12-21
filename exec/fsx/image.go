package fsx

import (
	"bytes"
	"fmt"
	"image"

	"github.com/veypi/aic-pod/exec/imageutil"
)

// §2.2 图片编解码（阈值/算法/格式判定）实现单一来源 = libs/imageutil，
// 本包只保留 read 管线形态（imageResult/imageContent/尺寸读取）。

// imageResult 生成可展示图片的 read 结果（§2.2 图片标准）：正文为空，事实全在
// attrs（mime/size/dimensions，2026-11-08 去冗余）：
//   - cloud（env.ImageData=false）：图片本就在 UFS，直接返回 image_path；
//   - host/page（env.ImageData=true）：返回 image_data（data URI，自包含），
//     超 600KB 自动压缩为 jpeg 并设置 image_compressed。
func imageResult(env *Env, abs string, data []byte, mime string) (*Result, error) {
	// 可解码校验（2026-12-21）：只看文件头会放过写了一半/损坏的图片，投给上游
	// 就是 invalid image（corrupted or truncated）400，坏图还会留在会话上下文里
	// 反复毒化后续每一轮。解不开就如实报错，不假装是图片。
	if !imageutil.IsDecodable(data, mime) {
		return nil, fsErr("read", "%s is not a decodable image (corrupted or truncated)", abs)
	}
	r := newResult()
	r.Attrs = map[string]string{"mime": mime}
	r.set("size", len(data))
	if w, h := imageDimensions(data); w > 0 {
		r.set("dimensions", fmt.Sprintf("%dx%d", w, h))
	}
	if !env.ImageData {
		r.Attrs["image_path"] = abs
		return r, nil
	}
	dataURI, compressedNote, err := imageutil.EncodeImageData(data, mime)
	if err != nil {
		return nil, fsErr("read", "image too large even after compression (%d bytes)", len(data))
	}
	if compressedNote != "" {
		r.Attrs["image_compressed"] = compressedNote
	}
	r.Attrs["image_data"] = dataURI
	return r, nil
}

// imageDimensions 读取图片尺寸（仅解析头部，不解码像素）。
func imageDimensions(data []byte) (width, height int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}
