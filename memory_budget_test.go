package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// 记忆体积预算:MEMORY.md 8KB / 全局 4KB,超限拒绝写入并提示先 memory(action=remove) 精简。
func TestAppendMemoryFileBudget(t *testing.T) {
	ws := t.TempDir()
	if _, err := appendMemoryFile(ws, memoryFile, "- "+strings.Repeat("x", memoryBudgetProject-10)); err != nil {
		t.Fatalf("预算内写入应成功: %v", err)
	}
	prev := readWorkspaceFile(ws, memoryFile)
	if _, err := appendMemoryFile(ws, memoryFile, "- 再多一条"); err == nil {
		t.Fatal("超过 8KB 应拒绝写入")
	} else if !strings.Contains(err.Error(), "remove") {
		t.Fatalf("错误信息应提示先 memory(action=remove) 精简: %v", err)
	}
	if got := readWorkspaceFile(ws, memoryFile); got != prev {
		t.Fatal("拒绝写入后文件内容不应变化")
	}
	if memoryBudget(globalMemoryFile) >= memoryBudget(memoryFile) {
		t.Fatal("全局记忆预算应小于工作区记忆预算")
	}
	if memoryBudget(agentsFile) != 0 {
		t.Fatal("AGENTS.md(指令文件)不应受记忆预算限制")
	}
}

// 记忆约定必须带上体积约束与合并指引,否则模型会继续膨胀式记忆。
func TestMemoryConventionBudgetHint(t *testing.T) {
	base := builtinPromptDefault(agent.PromptBase)
	for _, want := range []string{"8KB", "4KB", "合并"} {
		if !strings.Contains(base, want) {
			t.Fatalf("记忆约定缺少 %q 指引", want)
		}
	}
}

// 记忆约定必须显式排除流水账:代码与 git log 能读到的实现细节不算记忆,
// 否则模型会把每次开发过程都写进 MEMORY.md,占满预算并稀释真正有用的约束。
func TestMemoryConventionBansChangelog(t *testing.T) {
	base := builtinPromptDefault(agent.PromptBase)
	for _, want := range []string{"错误决策", "代码里读不到"} {
		if !strings.Contains(base, want) {
			t.Fatalf("记忆约定缺少 %q 约束", want)
		}
	}
}
