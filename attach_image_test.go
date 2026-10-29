package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// writeTestPNG 生成一张 w×h 的纯色 PNG 并写入 dir/name,返回绝对路径。
func writeTestPNG(t *testing.T, dir, name string, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("生成 PNG 失败:%v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("写文件失败:%v", err)
	}
	return path
}

// decodeDataURI 解出 data URI 的 MIME 与原始字节。
func decodeDataURI(t *testing.T, uri string) (string, []byte) {
	t.Helper()
	meta, payload, ok := strings.Cut(strings.TrimPrefix(uri, "data:"), ",")
	if !ok {
		t.Fatalf("data URI 格式不正确:%s", uri)
	}
	mt := strings.TrimSuffix(meta, ";base64")
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("base64 解码失败:%v", err)
	}
	return mt, data
}

// TestPrepareImagesLinksOnly 校验图片一律只发路径:不填 VisionImages(不把 base64 塞进
// 请求体),而是把文件路径拼进 prompt,由模型自行决定是否调用 view_image。
func TestPrepareImagesLinksOnly(t *testing.T) {
	dir := t.TempDir()
	big := writeTestPNG(t, dir, "big.png", 2000, 1000)
	small := writeTestPNG(t, dir, "small.png", 40, 30)

	req := &agent.StreamRequest{
		Images: []agent.ImageInput{
			{Path: big, Name: "big.png"},
			{Path: small, Name: "small.png"},
		},
	}
	a := &App{}
	a.prepareImages(req)
	attachAttachmentPrefix(req)

	if len(req.VisionImages) != 0 {
		t.Fatalf("图片不应再直发 vision,VisionImages = %d 张", len(req.VisionImages))
	}
	for _, want := range []string{big, small} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("prompt 应含图片路径 %q,实际 %q", want, req.Prompt)
		}
	}
	if strings.Contains(req.Prompt, "base64") {
		t.Errorf("prompt 不应含 base64 内容,实际 %q", req.Prompt)
	}
}

// TestPrepareImagesKeepsOriginalPrompt 校验清单附在原 prompt 之后(用户原话在前)。
func TestPrepareImagesKeepsOriginalPrompt(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 40, 30)
	req := &agent.StreamRequest{
		Prompt: "看看这个",
		Images: []agent.ImageInput{{Path: path, Name: "shot.png"}},
	}
	a := &App{}
	a.prepareImages(req)
	attachAttachmentPrefix(req)

	if len(req.VisionImages) != 0 {
		t.Fatalf("不应填 VisionImages,实际 %d 张", len(req.VisionImages))
	}
	if !strings.HasPrefix(req.Prompt, "看看这个") {
		t.Errorf("用户原话应在前,实际 %q", req.Prompt)
	}
	if !strings.Contains(req.Prompt, "shot.png") {
		t.Errorf("应出图片路径,实际 %q", req.Prompt)
	}
}

// TestPrepareImagesMissingFileDropped 文件已不存在时不再把死路径发给模型(避免白调工具)。
func TestPrepareImagesMissingFileDropped(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone.png")
	req := &agent.StreamRequest{Prompt: "看看", Images: []agent.ImageInput{{Path: gone, Name: "gone.png"}}}
	a := &App{}
	a.prepareImages(req)
	attachAttachmentPrefix(req)

	if strings.Contains(req.Prompt, "gone.png") {
		t.Errorf("不存在的路径不应出现在清单里,实际 %q", req.Prompt)
	}
	if req.Prompt != "看看" {
		t.Errorf("清单为空时 prompt 应原样,实际 %q", req.Prompt)
	}
}
