package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestImageThumbScales 校验超尺寸图片会被缩到长边 ≤ thumbMaxSide,并保持 PNG 格式。
func TestImageThumbScales(t *testing.T) {
	path := writeTestPNG(t, t.TempDir(), "big.png", 1200, 600)
	uri, err := imageThumbDataURI(path)
	if err != nil {
		t.Fatalf("生成缩略图失败:%v", err)
	}
	mt, _ := decodeDataURI(t, uri)
	if mt != "image/png" {
		t.Fatalf("带透明通道的 PNG 缩略图应保持 PNG,实际 MIME:%s", mt)
	}
	w, h := thumbDims(t, uri)
	if w != thumbMaxSide || h != thumbMaxSide/2 {
		t.Fatalf("缩略图应等比缩放为 %d×%d,实际 %d×%d", thumbMaxSide, thumbMaxSide/2, w, h)
	}
}

// TestImageThumbKeepsSmall 校验未超尺寸的小图原样转 data URI(不重编码)。
func TestImageThumbKeepsSmall(t *testing.T) {
	path := writeTestPNG(t, t.TempDir(), "small.png", 64, 32)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读文件失败:%v", err)
	}
	uri, err := imageThumbDataURI(path)
	if err != nil {
		t.Fatalf("生成缩略图失败:%v", err)
	}
	if want := encodeImageDataURI("image/png", raw); uri != want {
		t.Fatalf("小图应原样转 data URI(长度 %d),实际长度 %d", len(want), len(uri))
	}
}

// TestImageThumbMissing 校验文件不存在时返回空串(前端据此显示文件名占位)。
func TestImageThumbMissing(t *testing.T) {
	app := &App{}
	if got := app.ImageThumb(filepath.Join(t.TempDir(), "nope.png")); got != "" {
		t.Fatalf("文件不存在应返回空串,实际:%s", got)
	}
}

// thumbDims 从缩略图 data URI 解出宽高。
func thumbDims(t *testing.T, uri string) (int, int) {
	t.Helper()
	idx := strings.Index(uri, ";base64,")
	if idx < 0 {
		t.Fatalf("不是 base64 data URI")
	}
	data, err := base64.StdEncoding.DecodeString(uri[idx+len(";base64,"):])
	if err != nil {
		t.Fatalf("base64 解码失败:%v", err)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("解码缩略图失败:%v", err)
	}
	b := img.Bounds()
	return b.Dx(), b.Dy()
}
