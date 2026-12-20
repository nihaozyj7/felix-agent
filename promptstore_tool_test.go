package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// 内置工具描述:默认来自提示词文件,用户自定义后整段替换
func TestToolDescriptionOverride(t *testing.T) {
	isolateAppData(t)
	ls := findBuiltinTool("ls")
	if ls == nil {
		t.Fatal("缺少内置工具 ls")
	}
	if got := toolDescription("ls", agent.ToolView{}); got == "" || got != builtinPromptDefault("tool.ls") {
		t.Fatalf("未自定义时应返回提示词文件里的描述,got %q", got)
	}
	want := "自定义 ls 描述:只列文件名"
	writePromptOverrideForTest(t, "tool.ls", want)
	if got := toolDescription("ls", agent.ToolView{}); got != want {
		t.Fatalf("工具描述自定义未生效,got %q", got)
	}
	// 自定义应体现在发给模型的 schema 里
	var found bool
	for _, s := range builtinToolSchemas() {
		fn, _ := s["function"].(map[string]any)
		if fn["name"] == "ls" {
			if fn["description"] != want {
				t.Fatalf("schema 描述未使用自定义内容,got %v", fn["description"])
			}
			found = true
		}
	}
	if !found {
		t.Fatal("schema 中找不到 ls")
	}
}

// 每个内置工具在提示词文件里都必须有对应段落,且片段名合法
func TestToolDescKeysValid(t *testing.T) {
	docs := builtinPromptDocs()
	for _, tool := range builtinTools {
		key := toolDescKey(tool.Name)
		if !isValidPromptKey(key) {
			t.Errorf("工具 %s 的片段名 %q 不合法", tool.Name, key)
		}
		if strings.TrimSpace(docs[key]) == "" {
			t.Errorf("工具 %s 缺少提示词段落 %s", tool.Name, key)
		}
		if got := toolDescription(tool.Name, agent.ToolView{VisionCapable: true}); strings.TrimSpace(got) == "" {
			t.Errorf("工具 %s 渲染出的描述为空", tool.Name)
		}
	}
}

// 提示词文件里不许留「代码中已不存在的工具」的段落。
// 工具被移除或改名后,残留的 tool.* 段照样会随文件渲染给模型,变成一份幽灵工具说明
// (视频链路退役时就留下过这类残段);有用的东西要留就留注释,不留段落。
func TestToolDescNoOrphanSegment(t *testing.T) {
	known := map[string]bool{promptShellKey: true}
	for _, tool := range builtinTools {
		known[toolDescKey(tool.Name)] = true
	}
	for key := range builtinPromptDocs() {
		if !strings.HasPrefix(key, "tool.") || known[key] {
			continue
		}
		t.Errorf("提示词文件里有段落 %s,但代码中已无对应工具", key)
	}
}

// 命令工具的描述段落固定为 tool.shell(工具名随本机 shell 变,片段名不变)
func TestShellToolDescKey(t *testing.T) {
	if got := toolDescKey(shellToolName()); got != promptShellKey {
		t.Fatalf("命令工具片段名应为 %s,实际 %s", promptShellKey, got)
	}
	if got := toolDescKey("run_command"); got != promptShellKey {
		t.Fatalf("历史名 run_command 也应映射到 %s,实际 %s", promptShellKey, got)
	}
	// 渲染出的描述里要写出本机 shell 名,模型才知道该写哪种语法
	desc := toolDescription(shellToolName(), agent.ToolView{})
	if !strings.Contains(desc, shellToolName()) {
		t.Fatalf("命令工具描述未体现本机 shell 名: %q", desc)
	}
}

// 动态工具的描述按能力分档渲染(view_image 三档)。
// 断言渲染行为(三档文案各不相同、模板已求值、读图模型名被带入),不锁措辞。
func TestViewImageDescriptionByView(t *testing.T) {
	self := toolDescription("view_image", agent.ToolView{VisionCapable: true})
	if strings.TrimSpace(self) == "" || strings.Contains(self, "{{") {
		t.Fatalf("支持读图时的描述异常: %s", self)
	}
	helper := toolDescription("view_image", agent.ToolView{HelperModel: "vision-helper"})
	if !strings.Contains(helper, "vision-helper") {
		t.Fatalf("配置读图模型时应点名读图模型: %s", helper)
	}
	none := toolDescription("view_image", agent.ToolView{})
	if strings.TrimSpace(none) == "" {
		t.Fatalf("都不可用时的描述为空")
	}
	if self == helper || self == none || helper == none {
		t.Fatalf("三档描述应有区分,实际 self=%q helper=%q none=%q", self, helper, none)
	}
}
