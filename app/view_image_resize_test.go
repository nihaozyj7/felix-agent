package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareViewImageResize(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "alpha.png")
	writeFlatPNG(t, pngPath, 300, 180, 128)
	jpegPath := filepath.Join(dir, "portrait.jpg")
	writeJPEG(t, jpegPath, 180, 300)
	for _, tc := range []struct {
		name, path, mime string
		limit            int
		crop             viewCropSpec
		want             image.Point
		scaled           bool
	}{
		{"透明横图", pngPath, "image/png", 100, viewCropSpec{}, image.Pt(100, 60), true},
		{"纵图保持JPEG", jpegPath, "image/jpeg", 100, viewCropSpec{}, image.Pt(60, 100), true},
		{"刚好达上限", jpegPath, "image/jpeg", 300, viewCropSpec{}, image.Pt(180, 300), false},
		{"不放大", pngPath, "image/png", 400, viewCropSpec{}, image.Pt(300, 180), false},
		{"裁剪后已达标", pngPath, "image/png", 100, viewCropSpec{Enabled: true, X: 240, Y: 100}, image.Pt(60, 80), false},
		{"短边至少一像素", pngPath, "image/png", 10, viewCropSpec{Enabled: true, H: 1}, image.Pt(10, 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := prepareViewImageWithOptions(tc.path, viewImageOptions{MaxSize: tc.limit, Crop: tc.crop})
			if err != nil {
				t.Fatal(err)
			}
			if got.Scaled != tc.scaled || image.Pt(got.Width, got.Height) != tc.want {
				t.Fatalf("发送尺寸 %dx%d, scaled=%v, 期望 %v, scaled=%v", got.Width, got.Height, got.Scaled, tc.want, tc.scaled)
			}
			mt, data := uriPayload(t, got.DataURI)
			cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if mt != tc.mime || "image/"+format != tc.mime || image.Pt(cfg.Width, cfg.Height) != tc.want {
				t.Fatalf("发送内容与回执不符: %s (%s) %dx%d", mt, format, cfg.Width, cfg.Height)
			}
			if !tc.scaled && !tc.crop.Enabled {
				original, err := os.ReadFile(tc.path)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(original, data) {
					t.Fatal("无需缩小时应原样透传")
				}
			}
			if tc.scaled && mt == "image/png" {
				img, err := png.Decode(bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				if _, _, _, a := img.At(0, 0).RGBA(); a>>8 != 128 {
					t.Fatalf("透明通道丢失: %d", a>>8)
				}
			}
		})
	}
}

func TestPrepareViewImageResizeCropGrid(t *testing.T) {
	p := filepath.Join(t.TempDir(), "grid.png")
	writeFlatPNG(t, p, 460, 240, 255)
	got, err := prepareViewImageWithOptions(p, viewImageOptions{
		Crop:    viewCropSpec{Enabled: true, X: 60, Y: 40, W: 500, H: 500},
		MaxSize: 200,
		Grid:    viewGridSpec{Enabled: true, Step: 100, Labels: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	desc := viewImageDesc(viewImageTarget{name: "grid.png", img: got})
	for _, want := range []string{"原图 460x240", "x=60,y=40", "400x200", "发送尺寸 200x100", "100px", "原图像素"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("回执缺少 %q: %s", want, desc)
		}
	}
	_, data := uriPayload(t, got.DataURI)
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Size() != image.Pt(200, 100) {
		t.Fatalf("发送图尺寸: %v", img.Bounds())
	}
	// 原图 x=100,200 → 发送图 x=20,70;原图 y=100,200 → 发送图 y=30,80。
	for _, pt := range []image.Point{{20, 50}, {70, 50}, {45, 30}, {45, 80}, {0, 50}, {40, 50}, {45, 60}} {
		r, _, _, _ := img.At(pt.X, pt.Y).RGBA()
		wantLine := pt.X == 20 || pt.X == 70 || pt.Y == 30 || pt.Y == 80
		if (r>>8 > 20) != wantLine {
			t.Fatalf("网格位置错误: %v, R=%d", pt, r>>8)
		}
	}
	// 刻度是原图坐标 200,而不是发送图的 70 或裁剪区内的 140。
	ref := image.NewNRGBA(image.Rect(72, 2, 92, 11))
	draw.Draw(ref, ref.Bounds(), image.NewUniform(color.NRGBA{R: 20, G: 120, B: 200, A: 255}), image.Point{}, draw.Src)
	drawGridText(ref, 73, 3, "200", 1)
	for y := ref.Rect.Min.Y; y < ref.Rect.Max.Y; y++ {
		for x := ref.Rect.Min.X; x < ref.Rect.Max.X; x++ {
			if color.NRGBAModel.Convert(img.At(x, y)) != ref.NRGBAAt(x, y) {
				t.Fatalf("网格刻度应为 200,不符位置 (%d,%d)", x, y)
			}
		}
	}
}

func TestPrepareViewImageResizeGuards(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"huge.png", fakeHugePNG(65535, 65535), "像素"},
		{"tiny.webp", append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 64)...), "max_size"},
	} {
		p := filepath.Join(t.TempDir(), tc.name)
		if err := os.WriteFile(p, tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := prepareViewImageWithOptions(p, viewImageOptions{MaxSize: 100}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s 应拒绝并提示 %s: %v", tc.name, tc.want, err)
		}
	}
}
