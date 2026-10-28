package agent

import (
	"context"
	"strings"
	"testing"
)

// TestVisionImageHelpers 校验工具附图消息与降级消息的结构。
func TestVisionImageHelpers(t *testing.T) {
	imgs := []VisionImage{
		{DataURI: "data:image/png;base64,AAA", Name: "frames/t01.png"},
		{DataURI: "data:image/png;base64,BBB", Name: "frames/t02.png"},
	}
	msg := visionAttachMessage(imgs)
	parts, ok := msg["content"].([]map[string]any)
	if !ok {
		t.Fatalf("附图消息 content 应为 vision 数组,实际 %T", msg["content"])
	}
	// 1 个 text part + 2 个 image_url part
	if len(parts) != 3 {
		t.Fatalf("parts 数量 = %d,想要 3", len(parts))
	}
	if parts[0]["type"] != "text" || !strings.Contains(parts[0]["text"].(string), "frames/t01.png") {
		t.Fatalf("首个 part 应为含文件名的 text,实际 %v", parts[0])
	}
	if parts[1]["type"] != "image_url" {
		t.Fatalf("第二个 part 应为 image_url,实际 %v", parts[1])
	}

	// 降级消息:纯文本,只留一句占位(不含 base64、不重复图片地址)
	ph := visionImagePlaceholder(imgs)
	text, ok := ph["content"].(string)
	if !ok {
		t.Fatalf("降级消息 content 应为字符串,实际 %T", ph["content"])
	}
	if strings.Contains(text, "base64") {
		t.Fatalf("降级消息不应残留 base64:%s", text)
	}
	if strings.Contains(text, "frames/t02.png") {
		t.Fatalf("降级消息不应再列图片地址(路径已在 tool_calls 参数中):%s", text)
	}
	if !strings.Contains(text, "图片已查看") {
		t.Fatalf("降级消息应保留占位提示:%s", text)
	}
}

// TestEstimateMessagesTokensVision 校验 vision 数组 content 不再被估算器忽略。
func TestEstimateMessagesTokensVision(t *testing.T) {
	plain := []map[string]any{{"role": "user", "content": "看看这张图"}}
	withImg := []map[string]any{visionAttachMessage([]VisionImage{{DataURI: "data:image/png;base64,AA", Name: "a.png"}})}
	got, base := EstimateMessagesTokens(withImg), EstimateMessagesTokens(plain)
	if got < base+EstimateImageTokens {
		t.Fatalf("含图消息估算 = %d,应至少比纯文本 %d 多 %d", got, base, EstimateImageTokens)
	}
}

// TestAttachImageContext 校验工具经 ctx 登记图片与能力标记的读取。
func TestAttachImageContext(t *testing.T) {
	var sink []VisionImage
	ctx := context.WithValue(context.Background(), AttachImagesKey, &sink)
	ctx = context.WithValue(ctx, VisionCapableKey, true)
	ctx = context.WithValue(ctx, ModelKey, "vision-model")

	AttachImage(ctx, VisionImage{DataURI: "data:image/png;base64,AA", Name: "a.png"})
	if len(sink) != 1 || sink[0].Name != "a.png" {
		t.Fatalf("AttachImage 未登记到收集器:%+v", sink)
	}
	if !VisionCapable(ctx) || Model(ctx) != "vision-model" {
		t.Fatalf("能力标记读取失败:capable=%v model=%q", VisionCapable(ctx), Model(ctx))
	}
	// 无收集器时静默忽略(不 panic)
	AttachImage(context.Background(), VisionImage{Name: "b.png"})
}
