package main

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 静态 GIF 必须转成 PNG:上游视觉通道只接受 PNG/JPEG/WebP,原样透传会 400。
func TestPrepareViewImageConvertsGIF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "static.gif")

	// 单帧 GIF(带透明像素)
	pal := color.Palette{color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 0, 0}}
	img := image.NewPaletted(image.Rect(0, 0, 8, 8), pal)
	for i := 0; i < 8; i++ {
		img.SetColorIndex(i, i, 1)
	}
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatalf("生成 GIF 失败:%v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := prepareViewImage(path)
	if err != nil {
		t.Fatalf("静态 GIF 不应报错:%v", err)
	}
	if got.Mime != "image/png" {
		t.Fatalf("GIF 应转成 PNG,实际 Mime = %q", got.Mime)
	}
	if !strings.HasPrefix(got.DataURI, "data:image/png;base64,") {
		t.Fatalf("DataURI 前缀不对:%q", got.DataURI[:32])
	}
	if got.TranscodedFrom != "GIF" {
		t.Fatalf("应标记转码来源 GIF,实际 %q", got.TranscodedFrom)
	}
	note := got.Note()
	if !strings.Contains(note, "GIF") || !strings.Contains(note, "PNG") {
		t.Fatalf("说明应包含 GIF→PNG 提示,实际 %q", note)
	}
}
