package main

import (
	"testing"

	"felix/agent"
)

// TestToolLabelSetsCoversBuiltins 校验下发给前端的工具名表覆盖了全部内置工具,
// 且与 toolDisplayLabel 的展示结果一致(前端据此渲染,不再各自维护一份映射)。
func TestToolLabelSetsCoversBuiltins(t *testing.T) {
	a := &App{}
	sets := a.ToolLabelSets()
	for _, tool := range builtinTools {
		label, ok := sets.Builtin[tool.Name]
		if !ok || label == "" {
			t.Errorf("内置工具 %s 缺少中文名", tool.Name)
			continue
		}
		if got := toolDisplayLabel(tool.Name); got != label {
			t.Errorf("工具 %s 的中文名不一致:ToolLabelSets=%q toolDisplayLabel=%q", tool.Name, label, got)
		}
	}
	if len(sets.McpServers) == 0 || len(sets.McpTools) == 0 {
		t.Errorf("MCP 中文名表不应为空: %+v", sets)
	}
	// 返回的是副本:改动不会污染全局表
	sets.Builtin["ls"] = "被改了"
	if builtinToolLabels["ls"] == "被改了" {
		t.Errorf("ToolLabelSets 应返回副本,不能把内部映射暴露出去")
	}
}

// TestAttachImageLimitMatchesEngine 校验下发给前端的张数上限与引擎常量同源。
func TestAttachImageLimitMatchesEngine(t *testing.T) {
	a := &App{}
	if got := a.AttachImageLimit(); got != agent.MaxAttachedImages {
		t.Fatalf("AttachImageLimit = %d, 期望与 agent.MaxAttachedImages(%d) 一致", got, agent.MaxAttachedImages)
	}
}
