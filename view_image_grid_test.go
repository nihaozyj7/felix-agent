package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

func TestParseViewGridArgument(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		wantOn     bool
		wantStep   int
		wantLabels bool
		wantErr    bool
	}{
		{"缺省", ``, false, 0, false, false},
		{"null", `null`, false, 0, false, false},
		{"false", `false`, false, 0, false, false},
		{"true", `true`, true, defaultViewGridStep, true, false},
		{"数字", `100`, true, 100, true, false},
		{"对象", `{"step":80,"labels":false}`, true, 80, false, false},
		{"对象默认", `{}`, true, defaultViewGridStep, true, false},
		{"零间距", `0`, false, 0, false, true},
		{"负间距", `-10`, false, 0, false, true},
		{"非法", `"abc"`, false, 0, false, true},
		{"对象负间距", `{"step":-1}`, false, 0, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseViewGridArgument(json.RawMessage(c.raw))
			if (err != nil) != c.wantErr {
				t.Fatalf("err=%v, wantErr=%v", err, c.wantErr)
			}
			if err != nil {
				return
			}
			if got.Enabled != c.wantOn || got.Step != c.wantStep || got.Labels != c.wantLabels {
				t.Fatalf("got %+v, want enabled=%v step=%d labels=%v", got, c.wantOn, c.wantStep, c.wantLabels)
			}
		})
	}
}

func TestApplyViewGridDrawsLinesAndLabels(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	got := applyViewGrid(src, viewGridSpec{Enabled: true, Step: 100, Labels: true})
	// 网格线 x=100 上的像素应被染成偏红(不再是纯白)
	line := got.NRGBAAt(100, 50)
	if line.R != 255 || line.G == 255 || line.B == 255 {
		t.Fatalf("x=100 处应有网格线,像素=%+v", line)
	}
	// 非网格线位置保持原色
	if p := got.NRGBAAt(50, 50); p.R != 255 || p.G != 255 || p.B != 255 {
		t.Fatalf("非网格线像素不应被改,像素=%+v", p)
	}
	// 水平线 y=100
	if p := got.NRGBAAt(50, 100); p.R != 255 || p.G == 255 || p.B == 255 {
		t.Fatalf("y=100 处应有网格线,像素=%+v", p)
	}
	// 关闭 labels 时不应画坐标数字(顶部 x=103 附近会变白/黑)
	noLabels := applyViewGrid(src, viewGridSpec{Enabled: true, Step: 100, Labels: false})
	if bytes.Equal(pngBytes(t, got), pngBytes(t, noLabels)) {
		t.Fatal("labels=true 与 labels=false 的绘制结果应不同")
	}
	// 关闭网格时保持原图
	off := applyViewGrid(src, viewGridSpec{Enabled: false})
	if !bytes.Equal(pngBytes(t, src), pngBytes(t, off)) {
		t.Fatal("未启用网格时不应改图")
	}
}

func pngBytes(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// 带 grid 的图片准备:尺寸保持原样,字节与图内容因网格而改变,说明里带网格信息。
func TestPrepareViewImageWithGrid(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "grid.png")
	writeFlatPNG(t, srcPath, 300, 200, 255)
	orig, _ := os.ReadFile(srcPath)

	plain, err := prepareViewImage(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	gridded, err := prepareViewImageWithGrid(srcPath, viewGridSpec{Enabled: true, Step: 100, Labels: true})
	if err != nil {
		t.Fatal(err)
	}
	if gridded.Width != 300 || gridded.Height != 200 {
		t.Fatalf("网格后不应改变尺寸: %dx%d", gridded.Width, gridded.Height)
	}
	if gridded.GridStep != 100 || !gridded.GridLabels {
		t.Fatalf("网格信息未记录: %+v", gridded)
	}
	if !strings.Contains(gridded.Note(), "网格") || !strings.Contains(gridded.Note(), "100px") {
		t.Fatalf("Note 应说明网格参数: %q", gridded.Note())
	}
	if plain.Note() != "" || plain.GridStep != 0 {
		t.Fatalf("未传 grid 不应叠加网格: %+v %q", plain, plain.Note())
	}
	mt, data := uriPayload(t, gridded.DataURI)
	if mt != "image/png" {
		t.Fatalf("MIME = %s", mt)
	}
	if bytes.Equal(data, orig) {
		t.Fatal("加了网格后的图片应不同于原图")
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// 背景蓝色(20,120,200) 在网格线上应被红色混合改变
	if r, _, _, _ := img.At(50, 50).RGBA(); r>>8 != 20 {
		t.Fatalf("非网格区应保持原底色, R=%d", r>>8)
	}
	line := img.At(100, 50)
	if r, _, _, _ := line.RGBA(); r>>8 <= 20 {
		t.Fatalf("网格线处应混入红色, R=%d", r>>8)
	}
}

// JPEG 加网格:仍编码为 JPEG,尺寸不变。
func TestPrepareViewImageWithGridJPEG(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "grid.jpg")
	writeJPEG(t, p, 240, 160)
	got, err := prepareViewImageWithGrid(p, viewGridSpec{Enabled: true, Step: 80, Labels: false})
	if err != nil {
		t.Fatal(err)
	}
	if got.Mime != "image/jpeg" || got.Width != 240 || got.Height != 160 {
		t.Fatalf("JPEG 网格结果不对: %+v", got)
	}
	if strings.Contains(got.Note(), "labels") || !strings.Contains(got.Note(), "80px") {
		t.Fatalf("Note=%q", got.Note())
	}
}

// WebP 无法解码叠加网格时应明确报错。
func TestPrepareViewImageWithGridWebP(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tiny.webp")
	if err := os.WriteFile(p, append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), bytes.Repeat([]byte{0x01}, 64)...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareViewImageWithGrid(p, viewGridSpec{Enabled: true, Step: 100, Labels: true}); err == nil || !strings.Contains(err.Error(), "网格") {
		t.Fatalf("WebP 加网格应报错提示转换: %v", err)
	}
	// 不加网格时仍原样透传
	if _, err := prepareViewImage(p); err != nil {
		t.Fatalf("WebP 不加网格应可用: %v", err)
	}
}

// view_image 工具:传 grid 时发出去的 data URI 与不传不同,且回执说明已叠加网格。
func TestViewImageHandlerGrid(t *testing.T) {
	ws := t.TempDir()
	p := filepath.Join(ws, "shot.png")
	writeFlatPNG(t, p, 300, 200, 255)
	tool := findBuiltinTool("view_image")
	if tool == nil {
		t.Fatal("view_image 未注册")
	}

	var plain, gridded []agent.VisionImage
	res1, err := tool.Handler(viewImageCtx(ws, true, &plain), json.RawMessage(`{"path":"shot.png"}`))
	if err != nil || len(plain) != 1 {
		t.Fatalf("普通调用失败: res=%q err=%v sink=%d", res1, err, len(plain))
	}
	if strings.Contains(res1, "网格") {
		t.Fatalf("未传 grid 时不应提网格: %s", res1)
	}
	res2, err := tool.Handler(viewImageCtx(ws, true, &gridded), json.RawMessage(`{"path":"shot.png","grid":100}`))
	if err != nil || len(gridded) != 1 {
		t.Fatalf("grid 调用失败: res=%q err=%v sink=%d", res2, err, len(gridded))
	}
	if !strings.Contains(res2, "网格") || !strings.Contains(res2, "100px") {
		t.Fatalf("grid 回执应说明已叠加网格: %s", res2)
	}
	if plain[0].DataURI == gridded[0].DataURI {
		t.Fatal("传 grid 后附加的图片应与原图不同")
	}
	if _, err := tool.Handler(viewImageCtx(ws, true, &gridded), json.RawMessage(`{"path":"shot.png","grid":0}`)); err == nil {
		t.Fatal("grid=0 应报参数错误")
	}
}
