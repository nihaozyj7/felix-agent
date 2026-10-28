package main

import (
	"strings"
	"testing"
)

// TestListPromptsViewImageDynamic 校验面板里 view_image 的默认/当前文本是「按当前
// 默认模型能力渲染的动态描述」,而不是静态 Description(否则面板显示的「当前生效」
// 与实际发给模型的内容不一致)。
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

	// 默认模型能看图时,动态描述自称可直接看图
	if !strings.Contains(info.Default, "直接附加") {
		t.Errorf("vision 模型的默认描述应为动态文案,实际 %q", info.Default)
	}
	if info.Current != info.Default {
		t.Errorf("未覆盖时当前文本应等于默认文本")
	}
	// 静态 Description 与动态文案不同(证明面板不再用静态文本)
	static := findBuiltinTool("view_image").Description
	if info.Default == static {
		t.Errorf("面板仍展示静态 Description,未使用动态描述")
	}
}

// TestListPromptsViewImageHelper 校验默认模型不支持读图时,面板显示的是「交给读图模型」那条文案。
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
	if !strings.Contains(info.Default, "vision-model") {
		t.Errorf("不支持读图的模型下描述应点名读图模型,实际 %q", info.Default)
	}
}

// findPromptInfo 已在 prompts_api_test.go 定义(按 key 取片段),这里复用。
