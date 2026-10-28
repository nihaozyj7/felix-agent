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

// TestPrepareImagesSharesViewBudget 校验用户附件与 view_image 走同一套限额:
// 长边超限的大图在填入 VisionImages 前被等比缩小并转成 JPEG,合规小图原样透传。
func TestPrepareImagesSharesViewBudget(t *testing.T) {
	dir := t.TempDir()
	bigPath := writeTestPNG(t, dir, "big.png", 2000, 1000)
	smallPath := writeTestPNG(t, dir, "small.png", 40, 30)

	req := &agent.StreamRequest{
		Images: []agent.ImageInput{
			{Path: bigPath, Name: "big.png"},
			{Path: smallPath, Name: "small.png"},
		},
	}
	a := &App{}
	a.prepareImages(req, Settings{VisionModels: []string{"m1"}}, "m1")

	if len(req.VisionImages) != 2 {
		t.Fatalf("VisionImages 数量 = %d, 期望 2", len(req.VisionImages))
	}
	// 大图:缩到长边 maxViewImageSide(与 view_image 的处理结果一致),PNG 源保持 PNG
	mt, data := decodeDataURI(t, req.VisionImages[0].DataURI)
	if mt != "image/png" {
		t.Errorf("大图 MIME = %s, 期望 image/png(缩放后保持原格式)", mt)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("大图解码失败:%v", err)
	}
	if cfg.Width != maxViewImageSide {
		t.Errorf("大图缩放后宽 = %d, 期望 %d", cfg.Width, maxViewImageSide)
	}
	if cfg.Height != maxViewImageSide/2 {
		t.Errorf("大图缩放后高 = %d, 期望 %d(等比)", cfg.Height, maxViewImageSide/2)
	}
	if len(data) > maxViewImageBytes {
		t.Errorf("大图体积 %d 超过上限 %d", len(data), maxViewImageBytes)
	}
	// 小图:原样透传(不重编码)
	mtSmall, _ := decodeDataURI(t, req.VisionImages[1].DataURI)
	if mtSmall != "image/png" {
		t.Errorf("小图 MIME = %s, 期望 image/png(原样透传)", mtSmall)
	}
	// 走 vision 直发时不应再拼链接文本
	if strings.Contains(req.Prompt, "big.png") {
		t.Errorf("支持图片输入时不应拼链接文本, Prompt = %q", req.Prompt)
	}
}

// TestPrepareImagesUnsupportedModelSkipsVision 校验模型不支持图片输入时不读像素,
// 只把图片复制到临时目录并拼出链接文本。
func TestPrepareImagesUnsupportedModelSkipsVision(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 40, 30)
	req := &agent.StreamRequest{
		Prompt: "看看这个",
		Images: []agent.ImageInput{{Path: path, Name: "shot.png"}},
	}
	a := &App{}
	a.prepareImages(req, Settings{VisionModels: []string{"other"}}, "m1")

	if len(req.VisionImages) != 0 {
		t.Fatalf("模型不支持图片输入时不应填 VisionImages,实际 %d 张", len(req.VisionImages))
	}
	if !strings.Contains(req.Prompt, "看看这个") {
		t.Errorf("原 prompt 丢失:%q", req.Prompt)
	}
	if !strings.Contains(req.Prompt, ".png") {
		t.Errorf("应立即出图片链接文本,实际 %q", req.Prompt)
	}
}

// TestPrepareImagesRejectsOversized 校验超上限的图片被跳过(与 view_image 同一判据)。
func TestPrepareImagesRejectsOversized(t *testing.T) {
	dir := t.TempDir()
	// 造一个只有文件头、体积超过 20MB 的假图片:prepareViewImage 在 Stat 阶段即拒绝
	path := filepath.Join(dir, "huge.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("创建文件失败:%v", err)
	}
	if err := f.Truncate(maxImageBytes + 1); err != nil {
		f.Close()
		t.Fatalf("扩容失败:%v", err)
	}
	f.Close()

	req := &agent.StreamRequest{Images: []agent.ImageInput{{Path: path, Name: "huge.png"}}}
	a := &App{}
	a.prepareImages(req, Settings{VisionModels: []string{"m1"}}, "m1")

	if len(req.VisionImages) != 0 {
		t.Fatalf("超上限图片不应进入 VisionImages,实际 %d 张", len(req.VisionImages))
	}
}

// TestPrepareImagesPartialFailureNoted 校验部分图片处理失败时:其余图片照常附加,
// 且 prompt 里注明失败张数与文件名(否则用户附的图会静默消失)。
func TestPrepareImagesPartialFailureNoted(t *testing.T) {
	dir := t.TempDir()
	okPath := writeTestPNG(t, dir, "ok.png", 40, 30)
	badPath := filepath.Join(dir, "bad.png")
	f, err := os.Create(badPath)
	if err != nil {
		t.Fatalf("创建文件失败:%v", err)
	}
	if err := f.Truncate(maxImageBytes + 1); err != nil {
		f.Close()
		t.Fatalf("扩容失败:%v", err)
	}
	f.Close()

	req := &agent.StreamRequest{
		Prompt: "看这两张",
		Images: []agent.ImageInput{{Path: okPath, Name: "ok.png"}, {Path: badPath, Name: "bad.png"}},
	}
	a := &App{}
	a.prepareImages(req, Settings{VisionModels: []string{"m1"}}, "m1")

	if len(req.VisionImages) != 1 {
		t.Fatalf("正常图片应仍被附加,VisionImages = %d 张, 期望 1", len(req.VisionImages))
	}
	if !strings.Contains(req.Prompt, "看这两张") {
		t.Errorf("原 prompt 丢失:%q", req.Prompt)
	}
	if !strings.Contains(req.Prompt, "有 1 张图片处理失败") || !strings.Contains(req.Prompt, "bad.png") {
		t.Errorf("prompt 未注明失败图片,实际 %q", req.Prompt)
	}
}
