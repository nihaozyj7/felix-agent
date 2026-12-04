package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// 常驻 base 片段必须有篇幅上限:正文成本 = 字数 × 轮数,膨胀会吃掉全部收益。
//
// 本文件原为 memory_explore_test.go,测的是「探索纪律」段落常驻 base 且 ≤400 字。
// 用户裁决(2026-12)base 只保留代码里读不到的东西(身份/工作区/语言/记忆约定),
// 泛化纪律全部移出,因此改为对整段 base 的篇幅与形态设底线。
func TestBasePromptLength(t *testing.T) {
	base := builtinPromptDefault(agent.PromptBase)
	if strings.TrimSpace(base) == "" {
		t.Fatal("base 片段为空")
	}
	if n := len([]rune(base)); n > 1600 {
		t.Fatalf("常驻 base 片段过长(%d 字 > 1600),正文成本会随轮数放大", n)
	}
	if strings.Contains(base, "```") {
		t.Error("常驻 base 不应包含 markdown 代码围栏")
	}
}

// 工具调用约定:模型 84% 的轮次只发一个工具调用,任务耗时 ≈ 轮数 × 单轮往返,
// 所以 base 里要明确「互不依赖的调用放进同一批发出」。引擎只对 read/grep/glob/ls
// 真并发,其余同批仍串行执行但只花一次模型往返,正文只说「同一批」不说「并发」。
func TestBasePromptToolBatching(t *testing.T) {
	base := builtinPromptDefault(agent.PromptBase)
	for _, want := range []string{"工具调用", "同一批", "read", "edit"} {
		if !strings.Contains(base, want) {
			t.Fatalf("base 缺少同批工具调用说明 %q", want)
		}
	}
}
