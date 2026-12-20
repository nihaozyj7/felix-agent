package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// schema 要带上 crop/max_size 参数且是合法 JSON(两档都查:能力不同只是说明与 required 不同)。
func TestViewImageSchemaHasCropAndMaxSize(t *testing.T) {
	for _, needPrompt := range []bool{false, true} {
		raw := viewImageSchema(needPrompt)
		if !json.Valid(raw) {
			t.Fatalf("needPrompt=%v 的 schema 不是合法 JSON: %s", needPrompt, raw)
		}
		var s struct {
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		if _, ok := s.Properties["paths"]; ok {
			t.Fatal("旧 paths 只能兼容解析")
		}
		for _, k := range []string{"path", "max_size", "crop", "grid"} {
			if _, ok := s.Properties[k]; !ok {
				t.Fatalf("needPrompt=%v 缺参数 %s", needPrompt, k)
			}
		}
	}
}

func TestParseViewCropArgument(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantOn  bool
		want    [4]int // x,y,w,h
		wantErr bool
	}{
		{"缺省", ``, false, [4]int{}, false},
		{"null", `null`, false, [4]int{}, false},
		{"完整", `{"x":10,"y":20,"w":100,"h":80}`, true, [4]int{10, 20, 100, 80}, false},
		{"只给原点", `{"x":10,"y":20}`, true, [4]int{10, 20, 0, 0}, false},
		{"空对象看全图", `{}`, true, [4]int{0, 0, 0, 0}, false},
		{"负原点", `{"x":-1,"y":0,"w":10,"h":10}`, false, [4]int{}, true},
		{"零宽", `{"x":0,"y":0,"w":0,"h":10}`, false, [4]int{}, true},
		{"负高", `{"x":0,"y":0,"w":10,"h":-5}`, false, [4]int{}, true},
		{"非对象", `"10,20,30,40"`, false, [4]int{}, true},
		{"数组", `[1,2,3,4]`, false, [4]int{}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseViewCropArgument(json.RawMessage(c.raw))
			if (err != nil) != c.wantErr {
				t.Fatalf("err=%v, wantErr=%v", err, c.wantErr)
			}
			if err != nil {
				return
			}
			if got.Enabled != c.wantOn {
				t.Fatalf("Enabled=%v, want %v", got.Enabled, c.wantOn)
			}
			if got.Enabled && [4]int{got.X, got.Y, got.W, got.H} != c.want {
				t.Fatalf("区域 = %+v, want %v", got, c.want)
			}
		})
	}
}

// 裁剪后发送的像素必须就是原图那块区域(不缩放);回执要写明原图尺寸与查看区域。
func TestPrepareViewImageCrop(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "grad.png")
	writePNG(t, p, 300, 200) // 渐变:R=x%256, G=y%256, B=(x+y)%256 → 可反推来源坐标

	got, err := prepareViewImageWithOptions(p, viewImageOptions{
		Crop: viewCropSpec{Enabled: true, X: 100, Y: 50, W: 120, H: 80},
	})
	if err != nil {
		t.Fatalf("裁剪失败:%v", err)
	}
	if got.Width != 120 || got.Height != 80 {
		t.Fatalf("发送尺寸 = %dx%d,期望 120x80", got.Width, got.Height)
	}
	if got.SrcW != 300 || got.SrcH != 200 {
		t.Fatalf("原图尺寸应保留: %dx%d", got.SrcW, got.SrcH)
	}
	if got.CropX != 100 || got.CropY != 50 || got.CropW != 120 || got.CropH != 80 {
		t.Fatalf("裁剪信息未记录: %+v", got)
	}
	if _, data := uriPayload(t, got.DataURI); len(data) == 0 {
		t.Fatal("裁剪后应有图片数据")
	} else {
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("裁剪结果解码失败:%v", err)
		}
		if img.Bounds().Dx() != 120 || img.Bounds().Dy() != 80 {
			t.Fatalf("裁剪图尺寸 = %v", img.Bounds())
		}
		// 输出图 (0,0) 对应原图 (100,50)
		if c := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA); c.R != 100 || c.G != 50 || c.B != 150 {
			t.Fatalf("裁剪图 (0,0) = %+v,期望原图 (100,50) 的渐变值", c)
		}
		// 输出图 (5,7) 对应原图 (105,57)
		if c := color.NRGBAModel.Convert(img.At(5, 7)).(color.NRGBA); c.R != 105 || c.G != 57 || c.B != 162 {
			t.Fatalf("裁剪图 (5,7) = %+v,期望原图 (105,57) 的渐变值", c)
		}
	}
	note := got.DimsNote()
	for _, want := range []string{"原图 300x200", "x=100", "y=50", "120x80", "原图像素"} {
		if !strings.Contains(note, want) {
			t.Fatalf("DimsNote 应包含 %q,实际 %q", want, note)
		}
	}
}

// 裁剪越界/缺省边界/整图裁剪的行为。
func TestPrepareViewImageCropBounds(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "grad.png")
	writePNG(t, p, 300, 200)

	// 缺省 w/h:到右/下边界
	got, err := prepareViewImageWithOptions(p, viewImageOptions{Crop: viewCropSpec{Enabled: true, X: 200, Y: 150}})
	if err != nil {
		t.Fatalf("缺省 w/h 应可用:%v", err)
	}
	if got.Width != 100 || got.Height != 50 || got.CropW != 100 || got.CropH != 50 {
		t.Fatalf("回落到边界的结果不对: %+v", got)
	}
	// w/h 超出边界:夹到图内,不报错
	got, err = prepareViewImageWithOptions(p, viewImageOptions{Crop: viewCropSpec{Enabled: true, X: 250, Y: 150, W: 500, H: 500}})
	if err != nil {
		t.Fatalf("越界 w/h 应夹到图内:%v", err)
	}
	if got.CropW != 50 || got.CropH != 50 {
		t.Fatalf("应夹到 50x50,实际 %dx%d", got.CropW, got.CropH)
	}
	// 起点超出原图:明确报错(多半是坐标算错)
	if _, err := prepareViewImageWithOptions(p, viewImageOptions{Crop: viewCropSpec{Enabled: true, X: 400, Y: 0}}); err == nil ||
		!strings.Contains(err.Error(), "超出图片范围") {
		t.Fatalf("起点越界应报错,实际 err=%v", err)
	}
	// 区域就是整张图:不记裁剪(回执里不必提「只发送区域」)
	got, err = prepareViewImageWithOptions(p, viewImageOptions{Crop: viewCropSpec{Enabled: true, X: 0, Y: 0, W: 300, H: 200}})
	if err != nil {
		t.Fatalf("整图裁剪失败:%v", err)
	}
	if got.CropW != 0 || strings.Contains(got.DimsNote(), "只发送区域") {
		t.Fatalf("整图裁剪不应记为裁剪: %+v / %q", got, got.DimsNote())
	}
}

// 裁剪 + 网格:网格线按原图坐标的整数倍对齐,刻度也标原图坐标(不是裁剪后的局部坐标)。
func TestApplyViewGridOriginOffset(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	// 输出图左上角对应原图 x=60 → 原图 100 的网格线落在输出图 x=40
	got := applyViewGrid(src, viewGridSpec{Enabled: true, Step: 100, Labels: true, OriginX: 60})
	if p := got.NRGBAAt(40, 50); p.R != 255 || p.G == 255 || p.B == 255 {
		t.Fatalf("x=40 处应有网格线(原图 x=100),像素=%+v", p)
	}
	if p := got.NRGBAAt(0, 50); p.R != 255 || p.G != 255 || p.B != 255 {
		t.Fatalf("输出图 x=0 不是原图整百处,不应有竖线,像素=%+v", p)
	}
	// 刻度数字应是原图坐标 100(而非 40):与直接点阵绘制 "100" 的像素一致
	ref := image.NewNRGBA(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			ref.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	drawGridText(ref, 43, 3, "100", 2)
	for y := 2; y < 18; y++ {
		for x := 42; x < 80; x++ {
			if got.NRGBAAt(x, y) != ref.NRGBAAt(x, y) {
				t.Fatalf("顶部刻度 (x=%d,y=%d) 应为原图坐标 100,实际 %+v", x, y, got.NRGBAAt(x, y))
			}
		}
	}
}

// 裁剪 + 网格一起用时,刻度仍按原图(经由 prepare 的完整链路)。
func TestPrepareViewImageCropWithGrid(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "flat.png")
	writeFlatPNG(t, p, 300, 200, 255)
	got, err := prepareViewImageWithOptions(p, viewImageOptions{
		Crop: viewCropSpec{Enabled: true, X: 60, Y: 0, W: 200, H: 100},
		Grid: viewGridSpec{Enabled: true, Step: 100, Labels: false},
	})
	if err != nil {
		t.Fatalf("裁剪+网格失败:%v", err)
	}
	if got.Width != 200 || got.Height != 100 || got.GridStep != 100 {
		t.Fatalf("结果不对: %+v", got)
	}
	_, data := uriPayload(t, got.DataURI)
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// 原图 x=100 → 输出图 x=40 处是网格线(混入红色)
	if r, g, _, _ := img.At(40, 50).RGBA(); r>>8 <= 20 || g>>8 == 120 {
		t.Fatalf("原图 x=100 处应有网格线,实际 r=%d g=%d", r>>8, g>>8)
	}
	// 输出图 x=0(原图 x=60)处不应有网格线
	if r, g, _, _ := img.At(0, 50).RGBA(); r>>8 != 20 || g>>8 != 120 {
		t.Fatalf("输出图 x=0 不应有网格线,实际 r=%d g=%d", r>>8, g>>8)
	}
}

// view_image 传 crop 的回执要带原图尺寸与查看区域。
func TestViewImageHandlerCrop(t *testing.T) {
	ws := t.TempDir()
	p := filepath.Join(ws, "shot.png")
	writePNG(t, p, 300, 200)
	tool := findBuiltinTool("view_image")
	if tool == nil {
		t.Fatal("view_image 未注册")
	}
	var sink []agent.VisionImage
	res, err := tool.Handler(viewImageCtx(ws, true, &sink), json.RawMessage(`{"path":"shot.png","crop":{"x":100,"y":50,"w":120,"h":80}}`))
	if err != nil {
		t.Fatalf("执行失败:%v", err)
	}
	for _, want := range []string{"shot.png", "原图 300x200", "x=100", "y=50", "120x80"} {
		if !strings.Contains(res, want) {
			t.Fatalf("回执应包含 %q,实际 %q", want, res)
		}
	}
	if len(sink) != 1 {
		t.Fatalf("应附加 1 张图,实际 %d", len(sink))
	}
	// 未裁剪时不提「只发送区域」,但同样给出原图尺寸
	var plain []agent.VisionImage
	res, err = tool.Handler(viewImageCtx(ws, true, &plain), json.RawMessage(`{"path":"shot.png"}`))
	if err != nil {
		t.Fatalf("普通调用失败:%v", err)
	}
	if !strings.Contains(res, "原图 300x200") || strings.Contains(res, "只发送区域") {
		t.Fatalf("未裁剪回执应只带原图尺寸: %q", res)
	}
	// 参数错误要报错
	if _, err := tool.Handler(viewImageCtx(ws, true, &plain), json.RawMessage(`{"path":"shot.png","crop":{"x":500,"y":0}}`)); err == nil {
		t.Fatal("crop 起点越界应报错")
	}
}

// paths 一次看多张:共用 grid,逐张附加,回执逐张列出。
func TestViewImageHandlerPaths(t *testing.T) {
	ws := t.TempDir()
	writePNG(t, filepath.Join(ws, "a.png"), 120, 80)
	writePNG(t, filepath.Join(ws, "b.png"), 60, 40)
	tool := findBuiltinTool("view_image")

	var sink []agent.VisionImage
	res, err := tool.Handler(viewImageCtx(ws, true, &sink), json.RawMessage(`{"paths":["a.png","b.png"],"grid":100}`))
	if err != nil {
		t.Fatalf("多图调用失败:%v", err)
	}
	if len(sink) != 2 {
		t.Fatalf("应附加 2 张,实际 %d", len(sink))
	}
	for _, want := range []string{"a.png", "b.png", "原图 120x80", "原图 60x40", "网格", "100px"} {
		if !strings.Contains(res, want) {
			t.Fatalf("回执应包含 %q,实际 %q", want, res)
		}
	}
	// path + paths 一起给:合并去重
	var merged []agent.VisionImage
	_, err = tool.Handler(viewImageCtx(ws, true, &merged), json.RawMessage(`{"path":"a.png","paths":["a.png","b.png"]}`))
	if err != nil {
		t.Fatalf("path+paths 调用失败:%v", err)
	}
	if len(merged) != 2 {
		t.Fatalf("重复路径应去重,实际附加 %d 张", len(merged))
	}
	// crop 只配合单张
	if _, err := tool.Handler(viewImageCtx(ws, true, &merged), json.RawMessage(
		`{"paths":["a.png","b.png"],"crop":{"x":0,"y":0,"w":10,"h":10}}`)); err == nil ||
		!strings.Contains(err.Error(), "crop") {
		t.Fatalf("多图 + crop 应报错,实际 err=%v", err)
	}
	// 都没有 path/paths
	if _, err := tool.Handler(viewImageCtx(ws, true, &merged), json.RawMessage(`{}`)); err == nil {
		t.Fatal("缺 path/paths 应报错")
	}
}

// paths 中个别失败不影响其余:好的照样附加,坏的在回执里点名。
func TestViewImageHandlerPathsPartialFailure(t *testing.T) {
	ws := t.TempDir()
	writePNG(t, filepath.Join(ws, "ok.png"), 80, 60)
	tool := findBuiltinTool("view_image")
	var sink []agent.VisionImage
	res, err := tool.Handler(viewImageCtx(ws, true, &sink), json.RawMessage(`{"paths":["ok.png","gone.png","."]}`))
	if err != nil {
		t.Fatalf("部分失败不应整次报错:%v", err)
	}
	if len(sink) != 1 {
		t.Fatalf("应只附加 1 张,实际 %d", len(sink))
	}
	for _, want := range []string{"ok.png", "gone.png", "是目录"} {
		if !strings.Contains(res, want) {
			t.Fatalf("回执应包含 %q,实际 %q", want, res)
		}
	}
	// 全部失败才报错
	if _, err := tool.Handler(viewImageCtx(ws, true, &sink), json.RawMessage(`{"paths":["gone.png","."]}`)); err == nil {
		t.Fatal("全部失败应报错")
	}
}

// 单轮张数上限:超出部分不附加,并在回执里点名、给出后续做法。
func TestViewImageHandlerPathsOverLimit(t *testing.T) {
	ws := t.TempDir()
	writePNG(t, filepath.Join(ws, "a.png"), 40, 30)
	writePNG(t, filepath.Join(ws, "b.png"), 40, 30)
	tool := findBuiltinTool("view_image")
	// 预填到只剩 1 个空位
	sink := make([]agent.VisionImage, 0, agent.MaxAttachedImages)
	for i := 0; i < agent.MaxAttachedImages-1; i++ {
		sink = append(sink, agent.VisionImage{DataURI: "data:image/png;base64,AA", Name: "x.png"})
	}
	res, err := tool.Handler(viewImageCtx(ws, true, &sink), json.RawMessage(`{"paths":["a.png","b.png"]}`))
	if err != nil {
		t.Fatalf("执行失败:%v", err)
	}
	if len(sink) != agent.MaxAttachedImages {
		t.Fatalf("应附加到上限 %d,实际 %d", agent.MaxAttachedImages, len(sink))
	}
	if !strings.Contains(res, "未附加") || !strings.Contains(res, "b.png") || !strings.Contains(res, "上限") {
		t.Fatalf("回执应点名未附加的图片并说明上限: %q", res)
	}
}

// 不支持读图的模型 + 多张:逐张交读图模型代看,结论带图名回填。
func TestViewImageHandlerPathsHelperModel(t *testing.T) {
	ws := t.TempDir()
	writePNG(t, filepath.Join(ws, "a.png"), 40, 30)
	writePNG(t, filepath.Join(ws, "b.png"), 40, 30)
	tool := findBuiltinTool("view_image")
	// 只传 prompt 才允许代看;此处用不会走到网络的路径校验参数检查
	var sink []agent.VisionImage
	if _, err := tool.Handler(viewImageCtx(ws, false, &sink), json.RawMessage(`{"paths":["a.png","b.png"]}`)); err == nil ||
		!strings.Contains(err.Error(), "prompt") {
		t.Fatalf("不支持读图且没传 prompt 应报错,实际 err=%v", err)
	}
}

func TestViewImagePreviewAndLimit(t *testing.T) {
	ws := t.TempDir()
	writePNG(t, filepath.Join(ws, "a.png"), 120, 80)
	sink := make([]agent.VisionImage, agent.MaxAttachedImages-2)
	ctx := viewImageCtx(ws, true, &sink)
	call := findBuiltinTool("view_image").Handler
	for _, arg := range []string{`{"path":"a.png","max_size":0}`, `{"path":"a.png","max_size":-1}`, `{"path":"a.png","max_size":1.5}`} {
		if _, err := call(ctx, json.RawMessage(arg)); err == nil {
			t.Fatalf("应拒绝 %s", arg)
		}
	}
	res, err := call(ctx, json.RawMessage(`{"path":"a.png","max_size":60}`))
	if err != nil || !strings.Contains(res, "60x40") || !strings.Contains(res, "[3]") {
		t.Fatalf("预览: %s %v", res, err)
	}
	res, err = call(ctx, json.RawMessage(`{"paths":["gone.png","a.png","."]}`))
	if err != nil || len(sink) != agent.MaxAttachedImages || !strings.Contains(res, "[4]") || !strings.Contains(res, "gone.png") || strings.Contains(res, "是目录") || !strings.Contains(res, "未附加") {
		t.Fatalf("余量: %s %v", res, err)
	}
	res, err = call(ctx, json.RawMessage(`{"path":"."}`))
	if err != nil || !strings.Contains(res, "未附加") {
		t.Fatalf("满额不应读文件: %s %v", res, err)
	}
}
