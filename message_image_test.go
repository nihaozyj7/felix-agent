package main

import (
	"bytes"
	"image"
	"os"
	"path/filepath"
	"testing"
)

// TestImageThumbScales 校验超尺寸图片会被缩到长边 ≤ thumbMaxSide,并保持 PNG 格式。
func TestImageThumbScales(t *testing.T) {
	path := writeTestPNG(t, t.TempDir(), "big.png", 1200, 600)
	mt, data, err := thumbBytes(path, thumbMaxSide, thumbJPEGQuality)
	if err != nil {
		t.Fatalf("生成缩略图失败:%v", err)
	}
	if mt != "image/png" {
		t.Fatalf("带透明通道的 PNG 缩略图应保持 PNG,实际 MIME:%s", mt)
	}
	w, h := imageDims(t, data)
	if w != thumbMaxSide || h != thumbMaxSide/2 {
		t.Fatalf("缩略图应等比缩放为 %d×%d,实际 %d×%d", thumbMaxSide, thumbMaxSide/2, w, h)
	}
}

// TestImageThumbKeepsSmall 校验未超尺寸的小图原样返回(不重编码)。
func TestImageThumbKeepsSmall(t *testing.T) {
	path := writeTestPNG(t, t.TempDir(), "small.png", 64, 32)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读文件失败:%v", err)
	}
	mt, data, err := thumbBytes(path, thumbMaxSide, thumbJPEGQuality)
	if err != nil {
		t.Fatalf("生成缩略图失败:%v", err)
	}
	if mt != "image/png" || !bytes.Equal(data, raw) {
		t.Fatalf("小图应原样返回(长度 %d),实际 mime=%s 长度 %d", len(raw), mt, len(data))
	}
}

// TestImageThumbMissing 校验文件不存在时返回空串(前端据此显示文件名占位)。
func TestImageThumbMissing(t *testing.T) {
	app := &App{}
	if got := app.ImageThumbURL(filepath.Join(t.TempDir(), "nope.png")); got != "" {
		t.Fatalf("文件不存在应返回空串,实际:%s", got)
	}
}

// TestImageThumbURLIsNotDataURI 校验缩略图接口回的是可请求的 URL,而不是 data URI。
func TestImageThumbURLIsNotDataURI(t *testing.T) {
	app := &App{}
	path := writeTestPNG(t, t.TempDir(), "pic.png", 64, 32)
	u := app.ImageThumbURL(path)
	if u == "" || u[0] != '/' || !bytes.HasPrefix([]byte(u), []byte(localImagePrefix)) {
		t.Fatalf("应回本地图片 URL(前缀 %s),实际 %q", localImagePrefix, u)
	}
	if len(u) >= len("data:") && u[:5] == "data:" {
		t.Fatalf("不应再回 data URI: %q", u)
	}
}

// imageDims 从图片字节解出宽高。
func imageDims(t *testing.T, data []byte) (int, int) {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("解码缩略图失败:%v", err)
	}
	b := img.Bounds()
	return b.Dx(), b.Dy()
}
