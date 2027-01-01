package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writePNG 生成 w×h 的 PNQ 渐变图(非纯色,避免纯色压缩过于极端)。
func writePNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: uint8((x + y) % 256), A: 255})
		}
	}
	writeEncodedImage(t, path, func(f *os.File) error { return png.Encode(f, img) })
}

// writeFlatPNG 生成 w×h 的大色块(不透/透明可选) PNG:压缩很小,便于验证原图不被缩放。
func writeFlatPNG(t *testing.T, path string, w, h int, alpha uint8) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 20, G: 120, B: 200, A: alpha})
		}
	}
	writeEncodedImage(t, path, func(f *os.File) error { return png.Encode(f, img) })
}

// writeNoisePNG 生成 w×h 的高熵 PNG(几乎不可压缩),验证原图体积/尺寸都不再被处理。
func writeNoisePNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	seed := uint32(2463534242)
	next := func() uint8 {
		seed ^= seed << 13
		seed ^= seed >> 17
		seed ^= seed << 5
		return uint8(seed)
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: next(), G: next(), B: next(), A: 255})
		}
	}
	writeEncodedImage(t, path, func(f *os.File) error { return png.Encode(f, img) })
}

// writeJPEG 生成 w×h 的 JPEG 渐变图。
func writeJPEG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: uint8((x + y) % 256), A: 255})
		}
	}
	writeEncodedImage(t, path, func(f *os.File) error {
		return jpeg.Encode(f, img, &jpeg.Options{Quality: 90})
	})
}

func writeEncodedImage(t *testing.T, path string, encode func(*os.File) error) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("创建测试图片失败:%v", err)
	}
	defer f.Close()
	if err := encode(f); err != nil {
		t.Fatalf("编码测试图片失败:%v", err)
	}
}

// uriPayload 从 data URI 解析 MIME 与原始字节。
func uriPayload(t *testing.T, uri string) (string, []byte) {
	t.Helper()
	rest, ok := strings.CutPrefix(uri, "data:")
	if !ok {
		t.Fatalf("不是 data URI:%s", uri[:min(len(uri), 40)])
	}
	meta, payload, ok := strings.Cut(rest, ",")
	if !ok {
		t.Fatalf("data URI 缺少分隔符")
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("base64 解码失败:%v", err)
	}
	return strings.TrimSuffix(meta, ";base64"), data
}

// TestPrepareViewImage 验证新口径:原图原尺寸/原格式透传(不做缩放/裁剪/体积压缩),
// GIF 转 PNG 首帧,BMP 等上游不认的格式报错,超过读取保护上限的文件拒绝。
func TestPrepareViewImage(t *testing.T) {
	dir := t.TempDir()

	smallPath := filepath.Join(dir, "small.png")
	writePNG(t, smallPath, 120, 80)

	bigPath := filepath.Join(dir, "big.png")
	writeFlatPNG(t, bigPath, 2600, 1800, 255)

	hugeNoisePath := filepath.Join(dir, "noise.png")
	writeNoisePNG(t, hugeNoisePath, 2600, 1800)

	bigJPEGPath := filepath.Join(dir, "big.jpg")
	writeJPEG(t, bigJPEGPath, 2600, 1800)

	// 无法用标准库解码的格式(webp 文件头 + 64 字节占位)
	webpPath := filepath.Join(dir, "tiny.webp")
	if err := os.WriteFile(webpPath, append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), bytes.Repeat([]byte{0x01}, 64)...), 0o644); err != nil {
		t.Fatalf("写 webp 失败:%v", err)
	}

	t.Run("小图原样透传", func(t *testing.T) {
		got, err := prepareViewImage(smallPath)
		if err != nil {
			t.Fatalf("不应报错:%v", err)
		}
		if got.Scaled || got.Note() != "" {
			t.Fatalf("小图不应被处理/加说明:%+v", got)
		}
		if got.Width != 120 || got.Height != 80 {
			t.Fatalf("尺寸 = %dx%d,期望 120x80", got.Width, got.Height)
		}
		mt, data := uriPayload(t, got.DataURI)
		if mt != "image/png" {
			t.Fatalf("MIME = %s,期望 image/png", mt)
		}
		want, _ := os.ReadFile(smallPath)
		if !bytes.Equal(data, want) {
			t.Fatal("小图应原样透传原始字节")
		}
	})

	t.Run("大PNG不再缩放", func(t *testing.T) {
		got, err := prepareViewImage(bigPath)
		if err != nil {
			t.Fatalf("不应报错:%v", err)
		}
		if got.Scaled || got.Note() != "" {
			t.Fatalf("大图不应再自动缩放:%+v", got)
		}
		if got.Width != 2600 || got.Height != 1800 {
			t.Fatalf("尺寸 = %dx%d,期望保持 2600x1800", got.Width, got.Height)
		}
		mt, data := uriPayload(t, got.DataURI)
		if mt != "image/png" {
			t.Fatalf("MIME = %s,期望 image/png", mt)
		}
		want, _ := os.ReadFile(bigPath)
		if !bytes.Equal(data, want) {
			t.Fatal("大 PNG 应原样透传原始字节(不重编码/不缩小)")
		}
	})

	t.Run("大PNG保留透明通道", func(t *testing.T) {
		alphaPath := filepath.Join(dir, "alpha.png")
		writeFlatPNG(t, alphaPath, 2600, 1800, 128)
		got, err := prepareViewImage(alphaPath)
		if err != nil {
			t.Fatalf("不应报错:%v", err)
		}
		want, _ := os.ReadFile(alphaPath)
		if _, data := uriPayload(t, got.DataURI); !bytes.Equal(data, want) {
			t.Fatal("带透明通道 PNG 原样透传")
		}
	})

	t.Run("大噪声PNG不再压缩", func(t *testing.T) {
		got, err := prepareViewImage(hugeNoisePath)
		if err != nil {
			t.Fatalf("不应报错:%v", err)
		}
		if got.Width != 2600 || got.Height != 1800 {
			t.Fatalf("尺寸 = %dx%d,期望保持 2600x1800", got.Width, got.Height)
		}
		want, _ := os.ReadFile(hugeNoisePath)
		if _, data := uriPayload(t, got.DataURI); !bytes.Equal(data, want) {
			t.Fatal("高噪点大 PNG 应原样透传(不再压体积/转 JPEG)")
		}
	})

	t.Run("大JPEG原样透传", func(t *testing.T) {
		got, err := prepareViewImage(bigJPEGPath)
		if err != nil {
			t.Fatalf("不应报错:%v", err)
		}
		mt, data := uriPayload(t, got.DataURI)
		if mt != "image/jpeg" {
			t.Fatalf("MIME = %s,期望 image/jpeg", mt)
		}
		want, _ := os.ReadFile(bigJPEGPath)
		if !bytes.Equal(data, want) {
			t.Fatal("JPEG 应原样透传原始字节")
		}
	})

	t.Run("无法解码格式原样透传", func(t *testing.T) {
		got, err := prepareViewImage(webpPath)
		if err != nil {
			t.Fatalf("webp 应原样透传:%v", err)
		}
		if got.SrcW != 0 || got.Scaled {
			t.Fatalf("无法解码时应原样透传:%+v", got)
		}
		if mt, _ := uriPayload(t, got.DataURI); mt != "image/webp" {
			t.Fatalf("MIME = %s,期望 image/webp", mt)
		}
	})

	t.Run("超过读取保护上限拒绝", func(t *testing.T) {
		huge := filepath.Join(dir, "huge.png")
		f, err := os.Create(huge)
		if err != nil {
			t.Fatalf("创建失败:%v", err)
		}
		if err := f.Truncate(maxImageBytes + 1); err != nil {
			f.Close()
			t.Fatalf("截断失败:%v", err)
		}
		f.Close()
		if _, err := prepareViewImage(huge); err == nil {
			t.Fatalf("超过 %d MB 应报错", maxImageBytes>>20)
		}
	})
}

// TestFitWithin 缩略图仍用的等比计算。
func TestFitWithin(t *testing.T) {
	cases := []struct {
		w, h, limit  int
		wantW, wantH int
	}{
		{100, 50, 1568, 100, 50},
		{3000, 2000, 1568, 1568, 1045},
		{2000, 4000, 1568, 784, 1568},
		{100, 100000, 1568, 1, 1568},
	}
	for _, c := range cases {
		gotW, gotH := fitWithin(c.w, c.h, c.limit)
		if gotW != c.wantW || gotH != c.wantH {
			t.Fatalf("fitWithin(%d,%d,%d) = %d,%d,期望 %d,%d", c.w, c.h, c.limit, gotW, gotH, c.wantW, c.wantH)
		}
	}
}

// TestResizeImageFlatten 缩略图仍用:flatten 透明合成白底 / 保留 alpha。
func TestResizeImageFlatten(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2, 2)) // 全透明(零值)

	flat := resizeImage(src, 1, 1, true)
	if got := flat.NRGBAAt(0, 0); got.R != 255 || got.G != 255 || got.B != 255 || got.A != 255 {
		t.Fatalf("flatten 时透明像素应合成为白色不透明,实际 = %+v", got)
	}

	keep := resizeImage(src, 1, 1, false)
	if got := keep.NRGBAAt(0, 0); got.A != 0 {
		t.Fatalf("非 flatten 时应保留 alpha=0,实际 = %+v", got)
	}
}
