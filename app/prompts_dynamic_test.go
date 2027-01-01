package main

import (
	"strconv"
	"strings"
	"testing"

	"felix/agent"
)

// TestListPromptsViewImageDynamic 校验面板里 view_image 展示的是提示词文件里的
// 模板原文(可编辑),而「预览」按当前默认模型能力渲染出实际发给模型的那一档。
func TestListPromptsViewImageDynamic(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := NewApp()
	cfg := a.loadSettings()
	cfg.Models = []string{"text-only", "vision-model"}
	cfg.DefaultModel = "vision-model"
	cfg.VisionModels = []string{"vision-model"}
	cfg.VisionHelperModel = "vision-model"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatalf("保存设置失败:%v", err)
	}

	info := findPromptInfo(t, a, "tool.view_image")

	// 面板文本是模板原文(三档分支都在),未自定义时等于出厂默认
	if !strings.Contains(info.Default, "{{if .VisionCapable}}") {
		t.Errorf("面板应展示模板原文,实际 %q", info.Default)
	}
	if info.Current != info.Default {
		t.Errorf("未覆盖时当前文本应等于默认文本")
	}
	// 预览按默认模型能力(能看图)渲染出「直接附加」那一档:只断言渲染行为
	// (模板已求值、带出单轮图片数上限、没落到未配置那一档),不锁具体措辞。
	preview, err := a.PreviewPrompt("tool.view_image", info.Default)
	if err != nil {
		t.Fatalf("预览失败:%v", err)
	}
	if strings.Contains(preview, "{{") || strings.Contains(preview, "}}") {
		t.Errorf("vision 模型的预览应为渲染后的动态文案,实际 %q", preview)
	}
	if !strings.Contains(preview, strconv.Itoa(agent.MaxAttachedImages)) {
		t.Errorf("能读图那一档应带出单轮图片数上限 %d,实际 %q", agent.MaxAttachedImages, preview)
	}
	if strings.Contains(preview, "尚未配置读图模型") {
		t.Errorf("能读图时不应落到「未配置读图模型」那一档,实际 %q", preview)
	}
}

// TestListPromptsViewImageHelper 校验默认模型不支持读图时,预览渲染出「交给读图模型」那条文案。
func TestListPromptsViewImageHelper(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := NewApp()
	cfg := a.loadSettings()
	cfg.Models = []string{"text-only", "vision-model"}
	cfg.DefaultModel = "text-only"
	cfg.VisionModels = []string{"vision-model"}
	cfg.VisionHelperModel = "vision-model"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatalf("保存设置失败:%v", err)
	}

	info := findPromptInfo(t, a, "tool.view_image")
	preview, err := a.PreviewPrompt("tool.view_image", info.Default)
	if err != nil {
		t.Fatalf("预览失败:%v", err)
	}
	if !strings.Contains(preview, "vision-model") {
		t.Errorf("不支持读图的模型下预览应点名读图模型,实际 %q", preview)
	}
}

// findPromptInfo 已在 prompts_api_test.go 定义(按 key 取片段),这里复用。
