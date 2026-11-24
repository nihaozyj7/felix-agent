package main

import (
	"strings"
	"testing"
)

// TestPromptDefaultsDeclareAllVars 校验每个片段的出厂默认模板只引用它声明过的变量
// (否则「默认内容本身」就会被保存时的变量校验拒绝)。
func TestPromptDefaultsDeclareAllVars(t *testing.T) {
	for _, spec := range promptSpecs {
		def := builtinPromptDefault(spec.Key)
		if def == "" {
			t.Errorf("片段 %s 没有出厂默认内容", spec.Key)
			continue
		}
		if unknown := promptUndeclaredVars(def, spec); len(unknown) > 0 {
			t.Errorf("片段 %s 的默认模板引用了未声明变量 %v(声明:%v)", spec.Key, unknown, spec.Vars)
		}
	}
}

// TestSavePromptRejectsUnknownVars 校验保存时把写错的变量名直接报出来,
// 而不是静默渲染成空内容。
func TestSavePromptRejectsUnknownVars(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := NewApp()

	err := a.SavePrompt("identity", "工作区:{{.Workspace}} 语言:{{.Languge}}")
	if err == nil {
		t.Fatalf("未知变量 Languge 应被拒绝")
	}
	if !strings.Contains(err.Error(), "Languge") || !strings.Contains(err.Error(), "Workspace") {
		t.Errorf("错误文案应点名未知变量并列出可用变量,实际 %q", err.Error())
	}
	// 只引用声明变量的模板可以保存
	if err := a.SavePrompt("identity", "工作区:{{.Workspace}} 语言:{{.Language}}"); err != nil {
		t.Fatalf("合法模板应可保存:%v", err)
	}
	// 不提供变量的片段不接受任何变量引用
	if err := a.SavePrompt("memory_convention", "{{.Anything}}"); err == nil {
		t.Fatalf("无变量片段不应接受变量引用")
	}
	// 工具描述也是模板(可按模型能力分档),同样校验变量名
	if err := a.SavePrompt("tool.ls", "列出目录 {{.Whatever}}"); err == nil {
		t.Fatalf("工具描述引用未知变量应被拒绝")
	}
	if err := a.SavePrompt("tool.ls", "列出目录 {{.MaxImages}} 张图"); err != nil {
		t.Fatalf("工具描述引用已声明变量应可保存:%v", err)
	}
}

// TestToolDefaultsDeclareAllVars 校验每个内置工具的描述模板只引用声明过的变量。
func TestToolDefaultsDeclareAllVars(t *testing.T) {
	spec := promptSpec{Key: "tool", Vars: promptToolVarsHint}
	for key, tpl := range builtinPromptDocs() {
		if !strings.HasPrefix(key, "tool.") {
			continue
		}
		if unknown := promptUndeclaredVars(tpl, spec); len(unknown) > 0 {
			t.Errorf("工具片段 %s 引用了未声明变量 %v", key, unknown)
		}
	}
}

// TestPreviewPromptRejectsUnknownVars 预览与保存用同一套校验。
func TestPreviewPromptRejectsUnknownVars(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := NewApp()
	if _, err := a.PreviewPrompt("identity", "{{.Nope}}"); err == nil {
		t.Fatalf("预览未知变量应报错")
	}
	got, err := a.PreviewPrompt("identity", "语言:{{.Language}}")
	if err != nil {
		t.Fatalf("合法模板预览应成功:%v", err)
	}
	if !strings.Contains(got, "中文") {
		t.Errorf("预览应替换样例变量,实际 %q", got)
	}
}
