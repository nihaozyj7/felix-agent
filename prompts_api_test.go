package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// 提示词编辑 API:列表包含全部系统片段与内置工具描述
func TestListPrompts(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	items := a.ListPrompts()
	if len(items) != len(promptSpecs)+len(builtinTools) {
		t.Fatalf("片段数 %d, want %d", len(items), len(promptSpecs)+len(builtinTools))
	}
	byKey := map[string]PromptInfo{}
	for _, it := range items {
		byKey[it.Key] = it
		if strings.TrimSpace(it.Default) == "" {
			t.Errorf("片段 %s 缺少默认文本", it.Key)
		}
		if it.Customized {
			t.Errorf("初始状态不应有覆盖: %s", it.Key)
		}
	}
	if _, ok := byKey["identity"]; !ok {
		t.Error("缺少 identity 片段")
	}
	if it, ok := byKey["tool.ls"]; !ok || it.Kind != "tool" {
		t.Errorf("缺少工具描述片段 tool.ls: %+v", it)
	}
}

// 保存 → 生效 → 重置:提示词片段走模板,工具描述走纯文本
func TestSaveAndResetPrompt(t *testing.T) {
	isolateAppData(t)
	a := &App{}

	if err := a.SavePrompt("identity", "自定义身份，语言 {{.Language}}"); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	item := findPromptInfo(t, a, "identity")
	if !item.Customized || item.Current != "自定义身份，语言 {{.Language}}" {
		t.Fatalf("保存后列表状态不对: %+v", item)
	}
	sys := buildAgentSystem(defaultSettings(), "")
	if !strings.Contains(sys, "自定义身份，语言 中文") {
		t.Fatalf("覆盖未进入 system prompt:\n%s", sys)
	}

	if err := a.SavePrompt("tool.ls", "自定义 ls 描述"); err != nil {
		t.Fatalf("保存工具描述失败: %v", err)
	}
	if got := toolDescription("ls", agent.ToolView{}); got != "自定义 ls 描述" {
		t.Fatalf("工具描述覆盖未生效: %q", got)
	}
	if it := findPromptInfo(t, a, "tool.ls"); !it.Customized || it.Kind != "tool" {
		t.Fatalf("工具片段状态不对: %+v", it)
	}

	if err := a.ResetPrompt("identity"); err != nil {
		t.Fatalf("重置失败: %v", err)
	}
	if it := findPromptInfo(t, a, "identity"); it.Customized {
		t.Fatalf("重置后仍有覆盖: %+v", it)
	}
	if sys := buildAgentSystem(defaultSettings(), ""); !strings.Contains(sys, "你是 Felix，一个智能可靠的 AI 助手。") {
		t.Fatalf("重置后未回落默认:\n%s", sys)
	}
	// 重复重置不报错
	if err := a.ResetPrompt("identity"); err != nil {
		t.Fatalf("重复重置应成功: %v", err)
	}
}

// 保存校验:非法片段名、未知片段、空内容、坏模板一律拒绝
func TestSavePromptValidation(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	cases := []struct{ key, text, want string }{
		{"../evil", "x", "不合法"},
		{"not_exists", "x", "未知"},
		{"tool.not_exists", "x", "未知"},
		{"identity", "   ", "空"},
		{"identity", "坏模板:{{.Language", "语法"},
	}
	for _, c := range cases {
		err := a.SavePrompt(c.key, c.text)
		if err == nil {
			t.Fatalf("SavePrompt(%q) 应报错", c.key)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("SavePrompt(%q) 错误信息 %q 应包含 %q", c.key, err.Error(), c.want)
		}
	}
	if err := a.ResetPrompt("not_exists"); err == nil {
		t.Error("重置未知片段应报错")
	}
}

// 预览:系统片段用样例变量渲染,工具描述原样返回
func TestPreviewPrompt(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	got, err := a.PreviewPrompt("identity", "语言 {{.Language}} / 工作区 {{.Workspace}}")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "中文") || !strings.Contains(got, `C:\Users\me\project`) {
		t.Fatalf("预览未替换样例变量: %q", got)
	}
	if _, err := a.PreviewPrompt("identity", "坏{{.Language"); err == nil {
		t.Error("坏模板预览应报错")
	}
	if got, err := a.PreviewPrompt("tool.ls", "  纯文本  "); err != nil || got != "纯文本" {
		t.Fatalf("工具预览应原样返回: %q %v", got, err)
	}
	if _, err := a.PreviewPrompt("not_exists", "x"); err == nil {
		t.Error("未知片段预览应报错")
	}
}

// 导出:把当前生效的全部片段写成一份完整文件(含自定义内容),可直接整份编辑
func TestExportPrompts(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	writePromptOverrideForTest(t, "identity", "自定义身份")

	path, err := a.ExportPrompts()
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	if path != mustPromptPath(t) {
		t.Fatalf("导出路径应为提示词文件本身,实际 %s", path)
	}
	docs, err := readPromptOverrideDocs()
	if err != nil {
		t.Fatalf("导出文件无法解析: %v", err)
	}
	if len(docs) != len(builtinPromptDocs()) {
		t.Fatalf("导出应包含全部 %d 段,实际 %d", len(builtinPromptDocs()), len(docs))
	}
	if docs["identity"] != "自定义身份" {
		t.Fatalf("导出应保留自定义内容,实际 %q", docs["identity"])
	}
	for _, s := range promptSpecs {
		if strings.TrimSpace(docs[s.Key]) == "" {
			t.Errorf("导出文件缺少片段 %s", s.Key)
		}
	}
	// 导出后生效内容不变(导出不改变当前行为)
	if got := toolDescription("ls", agent.ToolView{}); !strings.Contains(got, "列出目录内容") {
		t.Fatalf("导出后工具描述异常: %q", got)
	}
}

// mustPromptPath 取提示词文件路径(测试辅助)
func mustPromptPath(t *testing.T) string {
	t.Helper()
	path, err := promptOverridePath()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func findPromptInfo(t *testing.T, a *App, key string) PromptInfo {
	t.Helper()
	for _, it := range a.ListPrompts() {
		if it.Key == key {
			return it
		}
	}
	t.Fatalf("列表里找不到片段 %s", key)
	return PromptInfo{}
}
