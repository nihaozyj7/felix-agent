package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// 探索纪律常驻:与记忆约定、工具使用约定一起写在 base 片段里,每轮无条件注入。
//
// 常驻而非 use_skill 按需加载的依据见 docs/promptlab/README.md:
// use_skill 要多一次完整往返(约 4k token),常驻只需正文 token × 轮数且属稳定前缀。
func TestExploreDisciplineInline(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()

	sys := buildAgentSystem(defaultSettings(), ws)
	if !strings.Contains(sys, "## 探索纪律") {
		t.Fatalf("system prompt 缺少探索纪律: %q", sys)
	}
	// 两条核心纪律必须在场:先定位后区间精读、只写结论
	for _, want := range []string{"grep", "start_line", "end_line"} {
		if !strings.Contains(sys, want) {
			t.Fatalf("探索纪律缺少关键措辞 %q: %q", want, sys)
		}
	}
	// 无工作区时同样在(它不再是 workspaceMemory 的一部分)
	if bare := buildAgentSystem(defaultSettings(), ""); !strings.Contains(bare, "## 探索纪律") {
		t.Fatalf("无工作区时也应注入探索纪律: %q", bare)
	}

	// 顺序:身份 → 记忆约定 → 工具使用约定 → 探索纪律(稳定前缀,顺序变化会让缓存失效)
	out := buildAgentSystem(defaultSettings(), ws)
	order := []string{"你是 Felix", "## 记忆约定", "## 工具使用约定", "## 探索纪律"}
	last := -1
	for _, seg := range order {
		idx := strings.Index(out, seg)
		if idx < 0 {
			t.Fatalf("base 片段缺少 %q: %q", seg, out)
		}
		if idx < last {
			t.Fatalf("base 片段顺序不对(%q 应在上一段之后): %q", seg, out)
		}
		last = idx
	}

	// 幂等:同样输入必须字节一致,否则破坏前缀缓存
	if a, b := buildAgentSystem(defaultSettings(), ws), buildAgentSystem(defaultSettings(), ws); a != b {
		t.Fatal("base 片段输出不稳定,会破坏前缀缓存")
	}
}

// 常驻段必须简短:正文成本 = 字数 × 轮数,膨胀会吃掉全部收益。
func TestExploreDisciplineLength(t *testing.T) {
	base := builtinPromptDefault(agent.PromptBase)
	if base == "" {
		t.Fatal("base 片段为空")
	}
	if n := len([]rune(base)); n > 1600 {
		t.Fatalf("常驻 base 片段过长(%d 字 > 1600),正文成本会随轮数放大", n)
	}
}
