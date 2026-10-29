package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 记忆约定提示:有工作区时恒定注入 system prompt,无工作区时不注入。
func TestMemoryConventionText(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()

	sys := buildAgentSystem(defaultSettings(), ws)
	if !strings.Contains(sys, "## 记忆约定") {
		t.Fatalf("system prompt 缺少记忆约定: %q", sys)
	}
	if !strings.Contains(sys, "memory(action=add)") || !strings.Contains(sys, "MEMORY.md") {
		t.Fatalf("记忆约定缺 memory/MEMORY.md 引导: %q", sys)
	}

	// 无工作区不注入(避免空工作区也塞提示)
	if s := workspaceMemory(""); s != "" {
		t.Fatalf("无工作区应返回空,got %q", s)
	}

	// 与 MEMORY.md 内容共存,且 MEMORY.md 在前
	if err := os.WriteFile(filepath.Join(ws, memoryFile), []byte("- 已有结论\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := workspaceMemory(ws)
	memIdx := strings.Index(out, "已有结论")
	convIdx := strings.Index(out, "## 记忆约定")
	if memIdx < 0 || convIdx < 0 {
		t.Fatalf("记忆与约定未共存: %q", out)
	}
	if memIdx > convIdx {
		t.Fatalf("记忆约定应在 MEMORY.md 之后: %q", out)
	}

	// 幂等:同样输入必须产出完全一致的文本,否则会破坏 system prompt 前缀缓存
	if a, b := workspaceMemory(ws), workspaceMemory(ws); a != b {
		t.Fatal("记忆约定输出不稳定,会破坏前缀缓存")
	}
}
