package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 记忆约定常驻 base 片段:与有没有工作区无关(合并前无工作区就没有约定)。
// 断言的是「约定仍在 + MEMORY.md 内容排在 base 之后」这两条结构性事实,
// 不绑定段落标题的具体措辞(base 是可编辑文本)。
func TestMemoryConventionText(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()

	sys := buildAgentSystem(defaultSettings(), ws)
	if !strings.Contains(sys, "记忆") {
		t.Fatalf("system prompt 缺少记忆约定: %q", sys)
	}

	// 无工作区时记忆文件为空,但约定照样在(它属于常驻 base,与工作区无关)
	if s := workspaceMemory(""); s != "" {
		t.Fatalf("无工作区不应有工作区记忆文本,got %q", s)
	}
	if bare := buildAgentSystem(defaultSettings(), ""); !strings.Contains(bare, "记忆") {
		t.Fatalf("无工作区时也应注入记忆约定: %q", bare)
	}

	// 与 MEMORY.md 内容共存,且 MEMORY.md 内容在 base 之后(base 是 system prompt 开头)
	if err := os.WriteFile(filepath.Join(ws, memoryFile), []byte("- 已有结论\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := buildAgentSystem(defaultSettings(), ws)
	memIdx := strings.Index(out, "已有结论")
	baseIdx := strings.Index(out, defaultSettings().Language) // base 里必然出现语言值
	if memIdx < 0 || baseIdx < 0 {
		t.Fatalf("记忆与约定未共存: %q", out)
	}
	if memIdx < baseIdx {
		t.Fatalf("MEMORY.md 内容应在 base(含记忆约定)之后: %q", out)
	}

	// 幂等:同样输入必须产出完全一致的文本,否则会破坏 system prompt 前缀缓存
	if a, b := buildAgentSystem(defaultSettings(), ws), buildAgentSystem(defaultSettings(), ws); a != b {
		t.Fatal("system prompt 输出不稳定,会破坏前缀缓存")
	}
}
