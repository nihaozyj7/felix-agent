package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// 工具使用约定:注入 system prompt(与是否有工作区无关),且支持用户覆盖
func TestToolGuideInSystemPrompt(t *testing.T) {
	isolateAppData(t)
	for _, ws := range []string{t.TempDir(), ""} {
		sys := buildAgentSystem(defaultSettings(), ws)
		if !strings.Contains(sys, "## 工具使用约定") {
			t.Fatalf("system prompt 缺少工具使用约定(ws=%q): %q", ws, sys)
		}
	}
	dir, err := promptOverrideDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tool_guide.md"), []byte("## 工具使用约定\n- 自定义纪律"), 0o644); err != nil {
		t.Fatal(err)
	}
	sys := buildAgentSystem(defaultSettings(), "")
	if !strings.Contains(sys, "自定义纪律") {
		t.Fatalf("工具使用约定的用户覆盖未生效: %q", sys)
	}
}

// 提示词片段:出厂默认全部可读、非空
func TestBuiltinPromptDefaultsPresent(t *testing.T) {
	for _, s := range promptSpecs {
		def := builtinPromptDefault(s.Key)
		if strings.TrimSpace(def) == "" {
			t.Errorf("片段 %s 缺少内置默认 prompts/%s.md", s.Key, s.Key)
		}
		if s.Title == "" || s.Desc == "" {
			t.Errorf("片段 %s 缺少标题或说明", s.Key)
		}
	}
	// 引擎包片段:默认嵌入在 agent 包,builtinPromptDefault 需能回落读到
	for _, key := range []string{agent.PromptIdentity, agent.PromptJudge, agent.PromptAutoContinue} {
		if strings.TrimSpace(agent.PromptDefault(key)) == "" {
			t.Errorf("引擎片段 %s 缺少内置默认", key)
		}
		if builtinPromptDefault(key) != agent.PromptDefault(key) {
			t.Errorf("引擎片段 %s 未回落到 agent 包默认", key)
		}
	}
}

// 片段名校验:路径穿越/非法字符一律拒绝
func TestPromptKeyValidation(t *testing.T) {
	cases := []struct {
		key  string
		want bool
	}{
		{"identity", true},
		{"memory_convention", true},
		{"tool.ls", true},
		{"tool.read_background", true},
		{"../evil", false},
		{"tool..ls", false},
		{"Identity", false},
		{"", false},
		{"a b", false},
		{strings.Repeat("a", 65), false},
	}
	for _, c := range cases {
		if got := isValidPromptKey(c.key); got != c.want {
			t.Errorf("isValidPromptKey(%q) = %v, want %v", c.key, got, c.want)
		}
	}
}

// 用户覆盖:优先覆盖文件;模板渲染替换变量
func TestPromptRenderOverride(t *testing.T) {
	isolateAppData(t)
	vars := map[string]any{"Language": "日语"}
	def := "默认:{{.Language}}"
	if got := promptRender("identity", def, vars); got != "默认:日语" {
		t.Fatalf("未覆盖时应渲染默认,got %q", got)
	}
	dir, err := promptOverrideDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "identity.md"), []byte("覆盖:请用{{.Language}}回答"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := promptRender("identity", def, vars); got != "覆盖:请用日语回答" {
		t.Fatalf("覆盖文件未生效,got %q", got)
	}
}

// 用户覆盖损坏(语法错误/空文件)时回落出厂默认,不能影响对话可用性
func TestPromptRenderFallbackOnBrokenOverride(t *testing.T) {
	isolateAppData(t)
	dir, err := promptOverrideDir()
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{"Language": "英语"}
	def := "默认:{{.Language}}"
	cases := []string{"坏模板:{{.Language", "", "   \n"}
	for _, content := range cases {
		if err := os.WriteFile(filepath.Join(dir, "identity.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := promptRender("identity", def, vars); got != "默认:英语" {
			t.Fatalf("覆盖内容 %q 应回落默认,got %q", content, got)
		}
	}
}

// 未提供的模板变量渲染为空(不产生 <no value> 噪音)
func TestPromptMissingVarRendersEmpty(t *testing.T) {
	isolateAppData(t)
	got := promptRender("identity", "语言「{{.Language}}」工作区[{{.Missing}}]", map[string]any{"Language": "中文"})
	if strings.Contains(got, "<no value>") {
		t.Fatalf("缺失变量不应输出 <no value>: %q", got)
	}
	if got != "语言「中文」工作区[]" {
		t.Fatalf("got %q", got)
	}
}

// 用户覆盖能一路生效到 agent 引擎的 system prompt(经 Config.PromptFunc)
func TestBuildAgentSystemUsesOverride(t *testing.T) {
	isolateAppData(t)
	dir, err := promptOverrideDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "identity.md"), []byte("自定义身份，语言 {{.Language}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	sys := buildAgentSystem(defaultSettings(), "")
	if !strings.Contains(sys, "自定义身份，语言 中文") {
		t.Fatalf("覆盖未注入 system prompt:\n%s", sys)
	}
	// 恢复默认(删覆盖文件)后回到出厂措辞
	if err := os.Remove(filepath.Join(dir, "identity.md")); err != nil {
		t.Fatal(err)
	}
	if sys := buildAgentSystem(defaultSettings(), ""); !strings.Contains(sys, "你是 Felix，一个智能可靠的 AI 助手。") {
		t.Fatalf("删除覆盖后未回落默认:\n%s", sys)
	}
}

// 记忆约定/探索纪律片段支持覆盖
func TestMemoryPromptsOverride(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()
	dir, err := promptOverrideDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory_convention.md"), []byte("## 记忆约定\n- 自定义约定"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "explore_discipline.md"), []byte("## 探索纪律\n- 自定义纪律"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := workspaceMemory(ws)
	if !strings.Contains(got, "自定义约定") || !strings.Contains(got, "自定义纪律") {
		t.Fatalf("覆盖未生效:\n%s", got)
	}
}

// 引擎默认身份模板:工作区为空时不输出工作区行,语言空值由调用点兜底
func TestAgentIdentityTemplate(t *testing.T) {
	tpl := agent.PromptDefault(agent.PromptIdentity)
	withWS, ok := agent.RenderPromptTemplate(tpl, map[string]any{"Workspace": `C:\ws`, "Language": "中文"})
	if !ok {
		t.Fatal("身份模板渲染失败")
	}
	if !strings.Contains(withWS, "当前工作区为: C:\\ws") || !strings.Contains(withWS, "请始终使用「中文」回复") {
		t.Fatalf("工作区/语言未注入:\n%s", withWS)
	}
	noWS, ok := agent.RenderPromptTemplate(tpl, map[string]any{"Workspace": "", "Language": "英文"})
	if !ok {
		t.Fatal("身份模板渲染失败")
	}
	if strings.Contains(noWS, "当前工作区") {
		t.Fatalf("工作区为空时不应输出工作区行:\n%s", noWS)
	}
}
