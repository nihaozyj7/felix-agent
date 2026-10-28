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

// writePNG 生成 w×h 的 PNG 测试图(渐变着色,避免纯色压缩得过于极端)。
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

// writeFlatPNG 生成 w×h 的纯色(半透明可选) PNG:压缩后极小,用于验证「大图缩放后仍保留 PNG」。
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

// writeNoisePNG 生成 w×h 的高噪点 PNG(几乎不可压缩),用于验证体积限额的兜底路径。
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

// writeJPEG 生成 w×h 的 JPEG 测试图。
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

// uriPayload 从 data URI 里解出 MIME 与原始字节。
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

// TestPrepareViewImage 校验限额处理的各条分支:原样 / 缩放(保持原格式) / 无法解码的格式。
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

	// 伪造一个无标准库解码器的格式(webp 文件头 + 少量数据)
	webpPath := filepath.Join(dir, "tiny.webp")
	if err := os.WriteFile(webpPath, append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), bytes.Repeat([]byte{0x01}, 64)...), 0o644); err != nil {
		t.Fatalf("写入 webp 失败:%v", err)
	}

	t.Run("小图原样", func(t *testing.T) {
		got, err := prepareViewImage(smallPath)
		if err != nil {
			t.Fatalf("不应报错:%v", err)
		}
		if got.Scaled {
			t.Fatalf("小图不应缩放:%+v", got)
		}
		if got.Width != 120 || got.Height != 80 {
			t.Fatalf("尺寸 = %dx%d,期望 120x80", got.Width, got.Height)
		}
		if mt, _ := uriPayload(t, got.DataURI); mt != "image/png" {
			t.Fatalf("MIME = %s,期望 image/png", mt)
		}
	})

	t.Run("大PNG缩放后仍为PNG", func(t *testing.T) {
		got, err := prepareViewImage(bigPath)
		if err != nil {
			t.Fatalf("不应报错:%v", err)
		}
		if !got.Scaled {
			t.Fatalf("大图应缩放:%+v", got)
		}
		if got.Width != maxViewImageSide {
			t.Fatalf("长边 = %d,期望 %d", got.Width, maxViewImageSide)
		}
		if got.Height != 1800*maxViewImageSide/2600 {
			t.Fatalf("短边 = %d,期望等比 %d", got.Height, 1800*maxViewImageSide/2600)
		}
		mt, data := uriPayload(t, got.DataURI)
		if mt != "image/png" {
			t.Fatalf("MIME = %s,期望 image/png(不应对 PNG 强转 JPEG)", mt)
		}
		if len(data) > maxViewImageBytes {
			t.Fatalf("处理后体积 %d 超过上限 %d", len(data), maxViewImageBytes)
		}
		if note := got.Note(); !strings.Contains(note, "PNG 原格式保留") {
			t.Fatalf("说明应提到保留 PNG,实际 %q", note)
		}
	})

	t.Run("大PNG保留透明通道", func(t *testing.T) {
		alphaPath := filepath.Join(dir, "alpha.png")
		writeFlatPNG(t, alphaPath, 2600, 1800, 128)
		got, err := prepareViewImage(alphaPath)
		if err != nil {
			t.Fatalf("不应报错:%v", err)
		}
		_, data := uriPayload(t, got.DataURI)
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("结果不是 PNG:%v", err)
		}
		if _, _, _, a := img.At(got.Width/2, got.Height/2).RGBA(); a >= 0xffff {
			t.Fatalf("半透明区域被合成成不透明(alpha=%d),应保留透明通道", a)
		}
	})

	t.Run("高噪点大PNG仍在限额内", func(t *testing.T) {
		got, err := prepareViewImage(hugeNoisePath)
		if err != nil {
			t.Fatalf("不应报错:%v", err)
		}
		mt, data := uriPayload(t, got.DataURI)
		if len(data) > maxViewImageBytes {
			t.Fatalf("处理后体积 %d 超过上限 %d", len(data), maxViewImageBytes)
		}
		if mt != "image/png" && mt != "image/jpeg" {
			t.Fatalf("MIME = %s,期望 PNG 或 JPEG", mt)
		}
		if got.Width > maxViewImageSide || got.Height > maxViewImageSide {
			t.Fatalf("处理后尺寸 %dx%d 超过长边上限 %d", got.Width, got.Height, maxViewImageSide)
		}
		if got.Note() == "" {
			t.Fatalf("缩放后应给出处理说明")
		}
	})

	t.Run("JPEG源保持JPEG", func(t *testing.T) {
		got, err := prepareViewImage(bigJPEGPath)
		if err != nil {
			t.Fatalf("不应报错:%v", err)
		}
		mt, _ := uriPayload(t, got.DataURI)
		if mt != "image/jpeg" {
			t.Fatalf("MIME = %s,期望 image/jpeg(原格式即 JPEG)", mt)
		}
		if got.Note() == "" {
			t.Fatalf("缩放后应给出处理说明")
		}
	})

	t.Run("无法解码格式原样透传", func(t *testing.T) {
		got, err := prepareViewImage(webpPath)
		if err != nil {
			t.Fatalf("小体积 webp 不应报错:%v", err)
		}
		if got.SrcW != 0 || got.Scaled {
			t.Fatalf("无法解码时应原样透传:%+v", got)
		}
		if mt, _ := uriPayload(t, got.DataURI); mt != "image/webp" {
			t.Fatalf("MIME = %s,期望 image/webp", mt)
		}
	})

	t.Run("超过原始体积上限", func(t *testing.T) {
		huge := filepath.Join(dir, "huge.png")
		f, err := os.Create(huge)
		if err != nil {
			t.Fatalf("创建失败:%v", err)
		}
		// 稀疏文件:只撑大 Stat 尺寸,不实际占用磁盘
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

// TestPreferLossless 校验哪些格式缩放后优先保持原格式。
func TestPreferLossless(t *testing.T) {
	cases := map[string]bool{
		"image/png":  true,
		"image/gif":  true,
		"image/jpeg": false,
	}
	for mt, want := range cases {
		if got := preferLossless(mt); got != want {
			t.Fatalf("preferLossless(%s) = %v,期望 %v", mt, got, want)
		}
	}
}

// TestFitWithin 校验等比缩放尺寸计算(含小于上限时原样返回、极端窄图至少 1 像素)。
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

// TestResizeImageFlatten 校验 flatten 开关:转 JPEG 时透明合成白底,保留 PNG 时 alpha 不丢。
func TestResizeImageFlatten(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2, 2)) // 全透明(默认零值)

	flat := resizeImage(src, 1, 1, true)
	if got := flat.NRGBAAt(0, 0); got.R != 255 || got.G != 255 || got.B != 255 || got.A != 255 {
		t.Fatalf("flatten 时透明像素应合成为白色不透明,实际 = %+v", got)
	}

	keep := resizeImage(src, 1, 1, false)
	if got := keep.NRGBAAt(0, 0); got.A != 0 {
		t.Fatalf("不 flatten 时应保留 alpha=0,实际 = %+v", got)
	}
}
