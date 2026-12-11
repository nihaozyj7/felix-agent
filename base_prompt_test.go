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
// 所以 base 里要明确「互不依赖的调用合并到一次请求发出」这一不变式。引擎只对
// read/grep/glob/ls 真并发,其余合并发出仍串行执行但只花一次模型往返,正文讲的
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
	// 点名可合并的只读工具,否则模型不知道哪些调用值得合并。
	for _, want := range []string{"read", "grep", "glob"} {
		if !strings.Contains(base, want) {
			t.Fatalf("base 未点名可合并的只读工具 %q", want)
		}
	}
}

// 派单判据:用户实测主模型把「五种互不相干的排序演示程序」全部自己串行写完,一次都没
// 调用 agent_spawn——base 缺「什么时候该派给协同 agent、什么时候自己做」的判据。
//
// 断言只锁不变式:base 点名 agent_spawn;该段里给出可派单工作的特征(彼此独立/可并行),
// 并成对给出「自己做」的边界(强顺序 / 需要同一份上下文)。判据必须与工具名同段,否则
// 「并行」这类词在其它小节也能撞上,断言会退化成空测。不锁具体措辞与标题。
func TestBasePromptDelegate(t *testing.T) {
	base := builtinPromptDefault(agent.PromptBase)
	if !strings.Contains(base, "agent_spawn") {
		t.Fatal("base 未点名 agent_spawn:模型不会想到把活派给协同 agent")
	}
	var block string
	for _, b := range strings.Split(base, "\n\n") {
		if strings.Contains(b, "agent_spawn") {
			block = b
			break
		}
	}
	if block == "" {
		t.Fatal("base 中 agent_spawn 所在段落为空")
	}
	// 可派单的特征:若干部分彼此独立、可并行。
	if !hasAny(block, "独立", "互不依赖", "可并行") {
		t.Fatal("base 未给出可派单工作的特征(彼此独立/可并行)")
	}
	// 自己做的一面:前后强顺序(后一步要用前一步的结果)。
	if !hasAny(block, "强顺序", "顺序") {
		t.Fatal("base 未给出「前后强顺序的活自己做」的边界")
	}
	// 自己做的一面:必须靠同一份上下文才能做对。
	if !hasAny(block, "同一份上下文", "同一上下文", "同一个上下文") {
		t.Fatal("base 未给出「需要同一份上下文就自己做」的边界")
	}
}

// hasAny 报告 s 是否包含 candidates 中的任意一个。
func hasAny(s string, candidates ...string) bool {
	for _, c := range candidates {
		if strings.Contains(s, c) {
			return true
		}
	}
	return false
}
