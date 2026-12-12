package main

import (
	"testing"

	"felix/agent"
)

/* 协同 agent 的用量如何进入「当前对话的总消耗」。
 *
 * 用户明确要求:状态栏的总 token 与缓存命中率要把协同 agent 的花费算进去
 * (那是「这个对话烧了多少」),而上下文占比、消息数这类业务指标不合并。
 * 这些用例守住的是同一条不变式:主对话维度的协同累计必须**单调**——
 * agent 被销毁后数字不能往回扣,重启后也不能归零。 */

func TestCollabUsageTotalAccumulatesAllFields(t *testing.T) {
	m, conv := newTestCollab(t)
	a1, err := m.spawn(conv, "写手", "写三章文档")
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	a2, err := m.spawn(conv, "调研", "查一下资料")
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}

	m.addUsage(conv, a1.ID, &agent.Usage{
		PromptTokens: 1200, CompletionTokens: 340, CacheHitTokens: 900, ReasoningTokens: 100,
	})
	m.addUsage(conv, a2.ID, &agent.Usage{
		PromptTokens: 800, CompletionTokens: 160, CacheHitTokens: 0, ReasoningTokens: 40,
	})

	// 单个 agent 一份、主对话合计一份
	av, ok := m.get(conv, a1.ID)
	if !ok {
		t.Fatal("拿不到 agent 视图")
	}
	if av.Usage.CacheHitTokens != 900 || av.Usage.ReasoningTokens != 100 {
		t.Fatalf("agent 用量少了缓存命中/思考字段: %+v", av.Usage)
	}

	got := m.usageTotal(conv)
	want := collabUsage{PromptTokens: 2000, CompletionTokens: 500, CacheHitTokens: 900, ReasoningTokens: 140}
	if got != want {
		t.Fatalf("主对话协同累计错误:\n got %+v\nwant %+v", got, want)
	}

	// 全 0 的占位事件(部分上游不报 usage)不该影响任何数字
	m.addUsage(conv, a1.ID, &agent.Usage{})
	if m.usageTotal(conv) != want {
		t.Fatalf("占位用量不该改变累计: %+v", m.usageTotal(conv))
	}
	// nil 用量直接忽略(引擎在某些失败路径上会这么发)
	m.addUsage(conv, a1.ID, nil)
	if m.usageTotal(conv) != want {
		t.Fatalf("nil 用量不该改变累计: %+v", m.usageTotal(conv))
	}
}

func TestCollabUsageTotalKeepsDestroyedAgents(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, err := m.spawn(conv, "写手", "写三章文档")
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	m.addUsage(conv, ag.ID, &agent.Usage{PromptTokens: 500, CompletionTokens: 200, CacheHitTokens: 400})

	// 销毁后:它的用量仍然算在这个对话头上(从单个 agent 求和会在这里往回扣)
	if !m.stop(conv, ag.ID, "写完了") {
		t.Fatal("销毁失败")
	}
	got := m.usageTotal(conv)
	if got.PromptTokens != 500 || got.CompletionTokens != 200 || got.CacheHitTokens != 400 {
		t.Fatalf("销毁后累计不应回退: %+v", got)
	}

	// 再派一个新的:累计继续往上加,不从头开始
	ag2, err := m.spawn(conv, "调研", "查资料")
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	m.addUsage(conv, ag2.ID, &agent.Usage{PromptTokens: 300, CompletionTokens: 100, CacheHitTokens: 250})
	if got := m.usageTotal(conv); got.PromptTokens != 800 || got.CompletionTokens != 300 {
		t.Fatalf("新 agent 的用量应叠加到同一份合计上: %+v", got)
	}
}

func TestCollabUsageTotalSurvivesRestart(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, err := m.spawn(conv, "写手", "写三章文档")
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	m.addUsage(conv, ag.ID, &agent.Usage{PromptTokens: 700, CompletionTokens: 210, CacheHitTokens: 600, ReasoningTokens: 70})
	// 用量事件之后引擎会紧跟着记一行 usage 日志,落盘正是由它触发的(见 collab_run.go);
	// 这里显式补一次落盘,避免用例依赖那条日志的实现细节。
	m.mu.Lock()
	m.saveLocked(conv, m.load(conv))
	m.mu.Unlock()

	// 模拟重启:新的 manager,内存里没有该主对话的状态
	m2 := newCollabManager()
	got := m2.usageTotal(conv)
	if got.PromptTokens != 700 || got.CompletionTokens != 210 || got.CacheHitTokens != 600 || got.ReasoningTokens != 70 {
		t.Fatalf("重启后协同累计应保留: %+v", got)
	}
}

func TestCollabUsageTotalEmptyConversation(t *testing.T) {
	m, conv := newTestCollab(t)
	if got := m.usageTotal(conv); got != (collabUsage{}) {
		t.Fatalf("没有协同 agent 时应为零值: %+v", got)
	}
}
