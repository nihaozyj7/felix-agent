package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// TestLimitRequestImages 校验图片张数截断:超过 agent.MaxAttachedImages 时只保留前 N 张,
// 并在 prompt 末尾注明被忽略的数量(不静默吞掉)。
func TestLimitRequestImages(t *testing.T) {
	mk := func(n int) []agent.ImageInput {
		out := make([]agent.ImageInput, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, agent.ImageInput{Path: filepath.Join("x", string(rune('a'+i))+".png")})
		}
		return out
	}

	// 未超限:原样返回,prompt 不变
	imgs := mk(agent.MaxAttachedImages)
	got, prompt := limitRequestImages(imgs, "你好")
	if len(got) != agent.MaxAttachedImages {
		t.Fatalf("未超限时数量 = %d, 期望 %d", len(got), agent.MaxAttachedImages)
	}
	if prompt != "你好" {
		t.Errorf("未超限时 prompt 不应变化,实际 %q", prompt)
	}

	// 超限:截断 + 注明
	over := mk(agent.MaxAttachedImages + 2)
	got, prompt = limitRequestImages(over, "你好")
	if len(got) != agent.MaxAttachedImages {
		t.Fatalf("超限后数量 = %d, 期望 %d", len(got), agent.MaxAttachedImages)
	}
	if !strings.HasPrefix(prompt, "你好") {
		t.Errorf("原 prompt 应保留在前,实际 %q", prompt)
	}
	if !strings.Contains(prompt, "已忽略") {
		t.Errorf("应注明被忽略的图片,实际 %q", prompt)
	}

	// 空 prompt 时不产生前导空行
	_, prompt = limitRequestImages(over, "   ")
	if strings.HasPrefix(prompt, "\n") {
		t.Errorf("空 prompt 不应产生前导换行,实际 %q", prompt)
	}
}

// TestPrepareImagesTruncates 校验用户附件与 view_image 共用张数上限:
// 超出 agent.MaxAttachedImages 的图片不进消息(路径也不拼),并在 prompt 中注明被忽略的数量。
func TestPrepareImagesTruncates(t *testing.T) {
	dir := t.TempDir()
	req := &agent.StreamRequest{}
	for i := 0; i < agent.MaxAttachedImages+3; i++ {
		name := string(rune('a'+i)) + ".png"
		path := writeTestPNG(t, dir, name, 8, 8)
		req.Images = append(req.Images, agent.ImageInput{Path: path, Name: name})
	}
	a := &App{}
	a.prepareImages(req)

	if len(req.Images) != agent.MaxAttachedImages {
		t.Fatalf("图片数 = %d, 期望截断到 %d", len(req.Images), agent.MaxAttachedImages)
	}
	if len(req.VisionImages) != 0 {
		t.Fatalf("不应填 VisionImages,实际 %d 张", len(req.VisionImages))
	}
	if !strings.Contains(req.Prompt, "已忽略") {
		t.Fatalf("应注明被忽略的图片,实际 %q", req.Prompt)
	}
	// 文件确实存在(排除因路径失效而少算的可能)
	if _, err := os.Stat(req.Images[0].Path); err != nil {
		t.Fatalf("测试图片应存在:%v", err)
	}
}
