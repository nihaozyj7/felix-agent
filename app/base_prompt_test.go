package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// 常驻 base 片段必须有篇幅上限:正文成本 = 字数 × 轮数,膨胀会吃掉全部收益。
//
// 本文件原为 memory_explore_test.go,测的是「探索纪律」段落常驻 base 且 ≤400 字。
// 用户裁决(2026-12)base 只保留代码里读不到的东西(身份/工作区/语言/工具调用约定),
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
// 所以 base 里要明确「互不依赖的调用合并到一次请求发出」这一不变式。引擎只对
// read/grep/ls 真并发,其余合并发出仍串行执行但只花一次模型往返,正文讲的
// 是「合并发出」而非「并发执行」。
//
// 只断言不变式(工具调用节的指引存在 + 点名了可合并的只读工具 + 讲清了有无依赖
// 的判断标准),不锁死具体措辞:正文用「同一条消息」还是「同一批」属文案选择,
// 锁措辞的断言会在每次润色正文时变成红灯。
func TestBasePromptToolBatching(t *testing.T) {
	base := builtinPromptDefault(agent.PromptBase)
	if !strings.Contains(base, "工具调用") {
		t.Fatal("base 缺少工具调用约定小节")
	}
	// 合并发出的意图:正文用「并行/同一批/同一条消息」任一表述都算讲清楚了。
	if !hasAny(base, "并行", "同一批", "同一条消息") {
		t.Fatal("base 未说明把互不依赖的调用合并发出")
	}
	// 判断标准:有无参数依赖决定合并还是串行。
	if !hasAny(base, "依赖", "串行") {
		t.Fatal("base 未说明有无依赖时的合并/串行判断标准")
	}
	// 点名可合并的只读操作(工具名或口语化说法都算),否则模型不知道哪些调用值得合并。
	if !hasAny(base, "read", "grep", "ls") {
		t.Fatal("base 未点名可合并的只读工具")
	}
}

// 派单判据(base 里「何时派给 agent_spawn」那段)已移除:工具只提供能力,
// 是否用由模型自己判断(见 AGENTS.md「工具只提供,不教何时用」),这类断言不再有。

// hasAny 报告 s 是否包含 candidates 中的任意一个。
func hasAny(s string, candidates ...string) bool {
	for _, c := range candidates {
		if strings.Contains(s, c) {
			return true
		}
	}
	return false
}

func TestLoopReviewPromptContract(t *testing.T) {
	p := builtinPromptDefault("loop_verify")
	for _, token := range []string{"plan", "review", "deliveryReleased", "PASS", "FAIL", "BLOCKED", "UNVERIFIED", "实证：交付：", "视觉：", "答复：", "档位", "token 消耗", "直接放行"} {
		if !strings.Contains(p, token) {
			t.Errorf("Loop 验收提示缺少协议字段 %s", token)
		}
	}
}
