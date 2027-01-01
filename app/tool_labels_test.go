package main

import (
	"strings"
	"testing"
)

// TestBuiltinToolsHaveChineseLabel 每个内置工具都必须有中文显示名,
// 否则界面上会露出 ls / view_image 这类内部标识符。
func TestBuiltinToolsHaveChineseLabel(t *testing.T) {
	for _, tool := range builtinTools {
		if label, ok := builtinToolLabels[tool.Name]; !ok || strings.TrimSpace(label) == "" {
			t.Errorf("内置工具 %q 缺少中文显示名", tool.Name)
		}
	}
}

// TestToolDisplayLabel 校验内置工具、内置 MCP 工具与未知工具的中文显示名。
func TestToolDisplayLabel(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"view_image", "读图"},
		{"web_fetch", "网页抓取"},
		{"read", "读取文件"},
		{"mcp__deepseek__search", "深度求索 / 网页搜索"},
		{"mcp__myserver__do_thing", "myserver / do_thing"},
		{"no_such_tool", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := toolDisplayLabel(c.name); got != c.want {
			t.Errorf("toolDisplayLabel(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestMCPToolLabelKeepsRawNameForMalformed 名称不是 mcp__server__tool 结构时原样返回。
func TestMCPToolLabelKeepsRawNameForMalformed(t *testing.T) {
	if got := mcpToolLabel("mcp__onlyoneseg"); got != "mcp__onlyoneseg" {
		t.Fatalf("mcpToolLabel = %q", got)
	}
	if got := mcpToolLabel("read"); got != "" {
		t.Fatalf("非 MCP 工具应返回空,got %q", got)
	}
}

// TestToolLabelMethodUsesChinese 宿主 ToolLabel 走统一中文名(事件 label 供前端直接展示)。
func TestToolLabelMethodUsesChinese(t *testing.T) {
	a := &App{}
	if got := a.ToolLabel("view_image"); got != "读图" {
		t.Fatalf("ToolLabel(view_image) = %q", got)
	}
	if got := a.ToolLabel("mcp__deepseek__search"); got != "深度求索 / 网页搜索" {
		t.Fatalf("ToolLabel(search) = %q", got)
	}
}
