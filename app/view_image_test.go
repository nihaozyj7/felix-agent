package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// minPNG 1×1 透明 PNG(用于让 view_image 与缩略图链路有真实图片内容可解码)。
var minPNG = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
	0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4,
	0x89, 0x00, 0x00, 0x00, 0x0A, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, 0xAE,
	0x42, 0x60, 0x82,
}

// viewImageCtx 构造 view_image 执行上下文(工作区 + 能力标记 + 附图收集器)。
func viewImageCtx(ws string, capable bool, sink *[]agent.VisionImage) context.Context {
	ctx := context.WithValue(context.Background(), agent.WorkspaceKey, ws)
	ctx = context.WithValue(ctx, agent.VisionCapableKey, capable)
	ctx = context.WithValue(ctx, agent.ModelKey, "test-model")
	return context.WithValue(ctx, agent.AttachImagesKey, sink)
}

// TestViewImageAttach 模型支持图片时,工具把图片登记到上下文中。
func TestViewImageAttach(t *testing.T) {
	ws := t.TempDir()
	p := filepath.Join(ws, "shot.png")
	if err := os.WriteFile(p, minPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	var sink []agent.VisionImage
	tool := findBuiltinTool("view_image")
	if tool == nil {
		t.Fatal("view_image 未注册")
	}
	res, err := tool.Handler(viewImageCtx(ws, true, &sink), json.RawMessage(`{"path":"shot.png"}`))
	if err != nil {
		t.Fatalf("执行失败:%v", err)
	}
	if !strings.Contains(res, "shot.png") {
		t.Fatalf("结果应提到图片,实际:%s", res)
	}
	if len(sink) != 1 || !strings.HasPrefix(sink[0].DataURI, "data:image/png;base64,") {
		t.Fatalf("未登记图片 data URI:%+v", sink)
	}
	if sink[0].Name != "shot.png" {
		t.Fatalf("图片名应为相对工作区路径,实际 %q", sink[0].Name)
	}
}

// TestViewImageNoVision 模型不支持图片且未配置读图模型时报错提示。
func TestViewImageNoVision(t *testing.T) {
	ws := t.TempDir()
	p := filepath.Join(ws, "shot.png")
	if err := os.WriteFile(p, minPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	var sink []agent.VisionImage
	tool := findBuiltinTool("view_image")
	_, err := tool.Handler(viewImageCtx(ws, false, &sink), json.RawMessage(`{"path":"shot.png"}`))
	if err == nil || !strings.Contains(err.Error(), "不支持图片输入") {
		t.Fatalf("应提示不支持图片输入,实际 err=%v", err)
	}
	if len(sink) != 0 {
		t.Fatalf("不支持时不应登记图片:%+v", sink)
	}
}

// TestViewImageDir 目录路径应报错,而不是当图片读。
func TestViewImageDir(t *testing.T) {
	ws := t.TempDir()
	var sink []agent.VisionImage
	tool := findBuiltinTool("view_image")
	if _, err := tool.Handler(viewImageCtx(ws, true, &sink), json.RawMessage(`{"path":"."}`)); err == nil {
		t.Fatal("目录应报错")
	}
}
