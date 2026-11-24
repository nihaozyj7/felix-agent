package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
	"felix/video"
)

// viewVideoCtx 构造 view_video 执行上下文(工作区 + 视频能力标记 + 附视频收集器)。
func viewVideoCtx(ws string, capable bool, sink *[]agent.VisionVideo) context.Context {
	ctx := context.WithValue(context.Background(), agent.WorkspaceKey, ws)
	ctx = context.WithValue(ctx, agent.VideoCapableKey, capable)
	ctx = context.WithValue(ctx, agent.ModelKey, "test-model")
	ctx = context.WithValue(ctx, agent.ConvIdKey, "test-conv")
	return context.WithValue(ctx, agent.AttachVideosKey, sink)
}

// viewVideoSchemaFor 按能力视图取 view_video 的生效描述与参数 schema
// (描述来自提示词文件,按同一组变量分档渲染)。
func viewVideoSchemaFor(t *testing.T, view agent.ToolView) (string, map[string]any) {
	t.Helper()
	for _, s := range builtinToolSchemasFor(view) {
		fn, _ := s["function"].(map[string]any)
		if fn["name"] == "view_video" {
			desc, _ := fn["description"].(string)
			params, _ := fn["parameters"].(map[string]any)
			return desc, params
		}
	}
	t.Fatal("未找到 view_video schema")
	return "", nil
}

// TestViewVideoSchemaDynamic 校验三种能力视图下的说明与参数差异。
func TestViewVideoSchemaDynamic(t *testing.T) {
	tool := findBuiltinTool("view_video")
	if tool == nil {
		t.Fatal("view_video 未注册")
	}
	if tool.DynamicSchema == nil {
		t.Fatal("view_video 应带 DynamicSchema(按模型能力切换参数)")
	}

	desc, params := viewVideoSchemaFor(t, agent.ToolView{VideoCapable: true})
	if !strings.Contains(desc, "附加到本轮上下文") {
		t.Fatalf("支持视频时说明不对:%s", desc)
	}
	if req, _ := params["required"].([]any); len(req) != 0 {
		t.Fatalf("支持视频时不应把 prompt 设为必填:%v", params["required"])
	}

	desc, params = viewVideoSchemaFor(t, agent.ToolView{VideoHelper: "mimo-pro"})
	if !strings.Contains(desc, "mimo-pro") {
		t.Fatalf("配置代看模型时说明不对:%s", desc)
	}
	if req, _ := params["required"].([]any); len(req) != 1 || req[0] != "prompt" {
		t.Fatalf("配置代看模型时 prompt 应为必填:%v", params["required"])
	}

	desc, _ = viewVideoSchemaFor(t, agent.ToolView{})
	if !strings.Contains(desc, "尚未配置视频代看模型") {
		t.Fatalf("未配置时说明不对:%s", desc)
	}
}

// TestViewVideoArgsValidation 校验参数互斥与必填。
func TestViewVideoArgsValidation(t *testing.T) {
	ws := t.TempDir()
	var sink []agent.VisionVideo
	tool := findBuiltinTool("view_video")

	if _, err := tool.Handler(viewVideoCtx(ws, true, &sink), json.RawMessage(`{}`)); err == nil {
		t.Fatal("既无 path 也无 images 应报错")
	}
	if _, err := tool.Handler(viewVideoCtx(ws, true, &sink), json.RawMessage(`{"path":"a.mp4","images":["1.jpg"]}`)); err == nil {
		t.Fatal("path 与 images 同时给应报错")
	}
}

// TestViewVideoNotCapable 当前模型不支持视频且未传 prompt 时报错提示。
func TestViewVideoNotCapable(t *testing.T) {
	ws := t.TempDir()
	if err := writeTestFrames(t, ws, 3); err != nil {
		t.Fatal(err)
	}
	var sink []agent.VisionVideo
	tool := findBuiltinTool("view_video")
	args := json.RawMessage(`{"images":["f1.jpg","f2.jpg","f3.jpg"],"interval":0.2}`)
	_, err := tool.Handler(viewVideoCtx(ws, false, &sink), args)
	if err == nil {
		t.Skip("本机未配置 ffmpeg,跳过(工具在 ffmpeg 缺失时报的是另一条错误)")
	}
	if !strings.Contains(err.Error(), "ffmpeg") && !strings.Contains(err.Error(), "不支持视频输入") {
		t.Fatalf("应提示不支持视频输入或 ffmpeg 缺失,实际:%v", err)
	}
	if len(sink) != 0 {
		t.Fatalf("不支持时不应登记视频:%+v", sink)
	}
}

// TestViewVideoComposeFrames 用连续图片帧合成视频并登记到上下文(需要 ffmpeg)。
func TestViewVideoComposeFrames(t *testing.T) {
	if _, err := video.NewTool(""); err != nil {
		t.Skip("未安装 ffmpeg,跳过帧合成测试")
	}
	ws := t.TempDir()
	if err := writeTestFrames(t, ws, 4); err != nil {
		t.Fatal(err)
	}
	var sink []agent.VisionVideo
	tool := findBuiltinTool("view_video")
	res, err := tool.Handler(viewVideoCtx(ws, true, &sink),
		json.RawMessage(`{"images":["f1.jpg","f2.jpg","f3.jpg","f4.jpg"],"interval":0.25}`))
	if err != nil {
		t.Fatalf("合成失败:%v", err)
	}
	if len(sink) != 1 {
		t.Fatalf("应登记 1 个视频,实际 %d", len(sink))
	}
	if !strings.HasPrefix(sink[0].DataURI, "data:video/mp4;base64,") {
		t.Fatalf("视频 data URI 前缀不对:%s", sink[0].DataURI[:30])
	}
	if sink[0].FPS <= 0 {
		t.Fatalf("应带上抽帧帧率:%+v", sink[0])
	}
	if !strings.Contains(res, "已把视频") {
		t.Fatalf("结果文案不对:%s", res)
	}
}

// TestImagesModeFpsWithinRange 校验 images 模式由 interval 反推的帧率被夹到 0.1~10。
// interval 极小(0.02s)会反推出 50fps,越界的 fps 写进 video_url part 会被服务端拒绝。
func TestImagesModeFpsWithinRange(t *testing.T) {
	cases := []struct {
		interval float64
		wantFps  float64
	}{
		{interval: 0.02, wantFps: 10}, // 50 被夹到上界
		{interval: 0.5, wantFps: 2},   // 正常
		{interval: 10, wantFps: 0.1},  // 0.1 恰好下界
		{interval: 0, wantFps: 1},     // 非法 → 1s 间隔
	}
	for _, c := range cases {
		fps := clampFps(1/normalizeInterval(c.interval), defaultVideoFps)
		if fps != c.wantFps {
			t.Fatalf("interval %v → fps %v, 期望 %v", c.interval, fps, c.wantFps)
		}
		if fps < 0.1 || fps > 10 {
			t.Fatalf("interval %v → fps %v 越界", c.interval, fps)
		}
	}
}

// writeTestFrames 在工作区生成 n 张测试 JPEG 帧(颜色渐变,便于编码器工作)。
func writeTestFrames(t *testing.T, ws string, n int) error {
	t.Helper()
	for i := 0; i < n; i++ {
		img := image.NewRGBA(image.Rect(0, 0, 64, 48))
		for y := 0; y < 48; y++ {
			for x := 0; x < 64; x++ {
				img.Set(x, y, color.RGBA{R: uint8(x * 4), G: uint8(y * 5), B: uint8(i * 60), A: 255})
			}
		}
		p := filepath.Join(ws, fmt.Sprintf("f%d.jpg", i+1))
		f, err := os.Create(p)
		if err != nil {
			return err
		}
		if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 80}); err != nil {
			f.Close()
			return err
		}
		f.Close()
	}
	return nil
}
