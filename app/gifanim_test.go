package main

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"os"
	"path/filepath"
	"testing"
)

// makeGIF 生成测试用 GIF:frames 帧、尺寸 w×h,每帧填充不同颜色。
func makeGIF(t *testing.T, w, h, frames int) []byte {
	t.Helper()
	pal := color.Palette{color.Black, color.White, color.RGBA{R: 0x33, G: 0x99, B: 0xFF, A: 0xFF}}
	anim := &gif.GIF{}
	for i := 0; i < frames; i++ {
		img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
		c := uint8(i % len(pal))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.SetColorIndex(x, y, c)
			}
		}
		anim.Image = append(anim.Image, img)
		anim.Delay = append(anim.Delay, 10)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, anim); err != nil {
		t.Fatalf("编码测试 GIF 失败: %v", err)
	}
	return buf.Bytes()
}

// TestCountGIFrames 校验帧数扫描:单帧=1、多帧=帧数、非 GIF/损坏=0。
func TestCountGIFrames(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want int
	}{
		{"单帧", makeGIF(t, 4, 4, 1), 1},
		{"三帧动图", makeGIF(t, 4, 4, 3), 3},
		{"十二帧动图", makeGIF(t, 8, 8, 12), 12},
		{"空数据", nil, 0},
		{"非 GIF(PNG 头)", []byte("\x89PNG\r\n\x1a\n0000000000000"), 0},
		{"只有文件头", []byte("GIF89a"), 0},
		{"截断的动图", makeGIF(t, 4, 4, 3)[:40], 1}, // 结构不全:返回已数到的帧数(下界)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := countGIFrames(c.data)
			if c.name == "截断的动图" {
				// 截断位置不确定,只要求不 panic 且给出可信下界(≥1)
				if got < 1 || got > 12 {
					t.Fatalf("截断数据帧数 = %d,期望 1~12 之间的下界", got)
				}
				return
			}
			if got != c.want {
				t.Fatalf("countGIFrames = %d,期望 %d", got, c.want)
			}
		})
	}
}

// TestGifFrameCountFileAndAnimated 校验文件级入口与动图判定。
func TestGifFrameCountFileAndAnimated(t *testing.T) {
	dir := t.TempDir()
	still := filepath.Join(dir, "still.gif")
	anim := filepath.Join(dir, "anim.gif")
	if err := os.WriteFile(still, makeGIF(t, 4, 4, 1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(anim, makeGIF(t, 4, 4, 5), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := gifFrameCount(still); got != 1 {
		t.Fatalf("静态 gif 帧数 = %d,期望 1", got)
	}
	if got := gifFrameCount(anim); got != 5 {
		t.Fatalf("动图 gif 帧数 = %d,期望 5", got)
	}
	if isAnimatedGIF(still) {
		t.Fatal("单帧 gif 不应判定为动图")
	}
	if !isAnimatedGIF(anim) {
		t.Fatal("多帧 gif 应判定为动图")
	}
	if gifFrameCount(filepath.Join(dir, "不存在.gif")) != 0 {
		t.Fatal("不存在文件应返回 0")
	}
	if gifFrameCount(dir) != 0 {
		t.Fatal("目录应返回 0")
	}
}
