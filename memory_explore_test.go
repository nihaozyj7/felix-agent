package main

import (
	"strings"
	"testing"
)

// 探索纪律常驻:有工作区时恒定注入 system prompt(与记忆约定并列),无工作区不注入。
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
	// 两条核心纪律必须在场:先定位后区间精读、只写结论带行号
	for _, want := range []string{"grep", "start_line", "end_line", "文件:行号"} {
		if !strings.Contains(sys, want) {
			t.Fatalf("探索纪律缺少关键措辞 %q: %q", want, sys)
		}
	}
	if strings.Contains(sys, "不复述代码原文") == false {
		t.Fatalf("探索纪律缺少「不复述代码原文」约束: %q", sys)
	}

	// 无工作区不注入(没有可探索的代码库)
	if s := workspaceMemory(""); s != "" {
		t.Fatalf("无工作区应返回空,got %q", s)
	}

	// 顺序:记忆约定在前,探索纪律在后(稳定前缀,顺序变化会让缓存失效)
	out := workspaceMemory(ws)
	convIdx := strings.Index(out, "## 记忆约定")
	expIdx := strings.Index(out, "## 探索纪律")
	if convIdx < 0 || expIdx < 0 {
		t.Fatalf("两段未共存: %q", out)
	}
	if convIdx > expIdx {
		t.Fatalf("探索纪律应在记忆约定之后: %q", out)
	}

	// 幂等:同样输入必须字节一致,否则破坏前缀缓存
	if a, b := workspaceMemory(ws), workspaceMemory(ws); a != b {
		t.Fatal("探索纪律输出不稳定,会破坏前缀缓存")
	}

	// 开关:关闭后不注入(promptlab 实验用它复现「常驻前」基线)
	prev := exploreDisciplineInline
	exploreDisciplineInline = false
	if s := workspaceMemory(ws); strings.Contains(s, "## 探索纪律") {
		t.Fatalf("开关关闭后不应注入探索纪律: %q", s)
	}
	exploreDisciplineInline = prev
	if s := workspaceMemory(ws); !strings.Contains(s, "## 探索纪律") {
		t.Fatalf("开关恢复后应重新注入: %q", s)
	}
}

// 常驻段必须简短:正文成本 = 字数 × 轮数,膨胀会吃掉全部收益。
func TestExploreDisciplineLength(t *testing.T) {
	n := len([]rune(exploreDisciplineText))
	if n > 400 {
		t.Fatalf("探索纪律常驻段过长(%d 字 > 400),正文成本会随轮数放大: %s", n, exploreDisciplineText)
	}
}
