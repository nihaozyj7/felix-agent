package main

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"felix/agent"
)

/* 阈值压缩(工具调用回合内越过阈值 → 让任务继续)与轮末压缩(一轮结束 →
 * 保证下一轮上下文质量)是两件独立的事,不能合并成一个概念(分工见
 * round_compact.go 文件头)。它们只在两处共用一套代码路径:都写同一份会话摘要
 * (compacted.summary),都用摘要块 + 固定 assistant 确认来呈现
 * (见 agent.SummaryBlock / EnsureSummaryAck)。
 *
 * 本文件固定住「共用那两处」的三条不变式(不是「两套机制合一」):
 *   1. 轮末压缩产出的摘要,进入下一轮请求时就是那条 user 摘要块 + 一条固定确认,
 *      不打补丁、不换角色、不出现第二段摘要
 *   2. 序列里已有摘要块 + 确认消息时,水位压缩不会造出第二段摘要或第二条确认
 *   3. 轮末压缩写进摘要的内容,在水位压缩重写摘要时被并入而不是被丢弃
 */

// TestRoundCompactSummaryFeedsNextRequest 轮末摘要 → 下一轮请求的呈现方式。
func TestRoundCompactSummaryFeedsNextRequest(t *testing.T) {
	srv, _ := roundCompactServer(t, "- 需求:只改前端样式\n- 已完成:按钮改蓝", http.StatusOK)
	a := roundCompactApp(t, srv.URL)

	summary := a.CompactRound("ct-ack-next", "- 需求:只改前端样式",
		"【本轮工具调用】共 1 次\n- edit: App.vue [ok]", 1)
	if strings.TrimSpace(summary) == "" {
		t.Fatal("轮末压缩应产出摘要")
	}

	// 前端把摘要与「已覆盖条数」写回对话,下一轮请求据此组装
	history := []agent.ChatMsg{
		{Role: "user", Content: "把按钮改成蓝色"},
		{Role: "assistant", Content: "已改成蓝色"},
		{Role: "user", Content: "再改成红色"},
	}
	msgs := agent.BuildAgentMessages(history, summary, 2, "顺便调整一下间距")

	// 摘要块 + 固定确认 + (未被覆盖的 user 历史与本轮 prompt 合并成一条 user)
	if len(msgs) != 3 {
		t.Fatalf("消息数 = %d, want 3(摘要块 + 确认 + 合并后的 user), msgs=%v", len(msgs), msgs)
	}
	if !agent.IsSummaryBlock(msgs[0]) {
		t.Fatalf("首条应为摘要块, got %v", msgs[0])
	}
	content, _ := msgs[0]["content"].(string)
	if !strings.Contains(content, "- 已完成:按钮改蓝") {
		t.Errorf("摘要块正文应与轮末压缩输出一致, got %q", content)
	}
	if !agent.IsSummaryAck(msgs[1]) {
		t.Errorf("摘要块之后应为固定 assistant 确认, got %v", msgs[1])
	}
	if role, _ := msgs[0]["role"].(string); role != "user" {
		t.Errorf("摘要块应以 user 角色注入(与既有压缩一致), got %q", role)
	}
	// 摘要块不能被 MergeAdjacentUsers 拼进用户消息:否则用户原话会被下一次
	// 压缩当摘要正文吸收(B 方案的原始动机)
	last, _ := msgs[2]["content"].(string)
	if strings.HasPrefix(last, agent.SummaryMsgPrefix) {
		t.Errorf("用户消息不应以摘要前缀开头, got %q", last)
	}
	if !strings.Contains(last, "再改成红色") || !strings.Contains(last, "顺便调整一下间距") {
		t.Errorf("未覆盖历史与当前 prompt 应合并成一条 user, got %q", last)
	}
	if n := countSummaryBlocks(msgs); n != 1 {
		t.Errorf("摘要块应只有 1 个, got %d", n)
	}
	if n := countSummaryAcks(msgs); n != 1 {
		t.Errorf("固定确认消息应只有 1 条, got %d", n)
	}
}

// countSummaryAcks 统计序列里的固定 assistant 确认消息条数。
func countSummaryAcks(msgs []map[string]any) int {
	n := 0
	for _, m := range msgs {
		if agent.IsSummaryAck(m) {
			n++
		}
	}
	return n
}

// TestWaterCompactionKeepsSingleSummaryAndAck 已有摘要块 + 确认消息时,
// 水位压缩重写摘要不能造出第二段摘要或第二条确认。
func TestWaterCompactionKeepsSingleSummaryAndAck(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	srv := fakeSummaryServer(t, "- 新增:第三问已处理")
	defer srv.Close()

	app := &App{}
	cfg := Settings{TitleModel: "m"}
	// 轮末压缩写回的摘要块与确认消息都在序列最前面
	messages := []map[string]any{
		agent.SummaryBlock("- 已完成:按钮改蓝"),
		agent.SummaryAckMessage(),
		{"role": "user", "content": strings.Repeat("a", 20000)},
		{"role": "assistant", "content": "r1"},
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "r2"},
		{"role": "user", "content": "第三问"},
	}
	removed, _, summary := app.compactMessages(context.Background(), "ct-ack-water", srv.URL, "k", cfg, &messages, 1000)
	if removed == 0 || summary == "" {
		t.Fatalf("应触发整块压缩: removed=%d summary=%q", removed, summary)
	}
	if n := countSummaryBlocks(messages); n != 1 {
		t.Fatalf("摘要块应只有 1 个, got %d, msgs=%v", n, messages)
	}
	if n := countSummaryAcks(messages); n != 1 {
		t.Fatalf("固定确认消息应只有 1 条, got %d", n)
	}
	if !agent.IsSummaryAck(messages[1]) {
		t.Errorf("摘要块之后应紧跟确认消息, got %v", messages[1])
	}
	content, _ := messages[0]["content"].(string)
	if !strings.Contains(content, "按钮改蓝") {
		t.Errorf("轮末压缩写进摘要的内容不应被水位压缩丢弃, got %q", content)
	}
	if !strings.Contains(content, "第三问已处理") {
		t.Errorf("本次生成的摘要段应并入摘要块, got %q", content)
	}
	// 序列必须 user/assistant 交替(除 tool 消息):连续 user 会被上游视为非法
	for i := 1; i < len(messages); i++ {
		prev, _ := messages[i-1]["role"].(string)
		cur, _ := messages[i]["role"].(string)
		if prev == "user" && cur == "user" {
			t.Fatalf("第 %d/%d 条为连续 user, 序列非法: %v", i, i+1, messages)
		}
	}
}

// TestRoundCompactThenContinueSameConversation 轮末压缩连续两轮:
// 摘要单调累积,不重复条目、不超上限;第二轮请求只带摘要 + 当轮消息。
func TestRoundCompactThenContinueSameConversation(t *testing.T) {
	srv, calls := roundCompactServer(t, "- 需求:改样式\n- 已完成:第一项\n- 已完成:第二项", http.StatusOK)
	a := roundCompactApp(t, srv.URL)

	first := a.CompactRound("ct-seq", "", "【本轮工具调用】共 1 次\n- edit: App.vue [ok]", 1)
	if first == "" {
		t.Fatal("第一轮应产出摘要")
	}
	second := a.CompactRound("ct-seq", first, "【本轮工具调用】共 1 次\n- edit: ChatPane.vue [ok]", 1)
	if second == "" {
		t.Fatal("第二轮应产出摘要")
	}
	if _, n := calls(); n != 2 {
		t.Errorf("两轮各调一次摘要模型, calls = %d", n)
	}
	// 第二轮的模型输入必须带着第一轮的摘要(累积),而不是从零开始;
	// 覆盖全部历史时序列 = 摘要块 + 固定确认 + 当前 prompt
	msgs := agent.BuildAgentMessages(nil, second, 4, "继续")
	if len(msgs) != 3 || !agent.IsSummaryBlock(msgs[0]) || !agent.IsSummaryAck(msgs[1]) {
		t.Fatalf("覆盖全部历史时序列应为摘要块 + 确认 + prompt, got %v", msgs)
	}
	if c, _ := msgs[0]["content"].(string); !strings.Contains(c, "已完成:第一项") || !strings.Contains(c, "已完成:第二项") {
		t.Errorf("摘要应累积两轮内容, got %q", c)
	}
	if n := countSummaryBlocks(msgs); n != 1 {
		t.Errorf("摘要块应只有 1 个, got %d", n)
	}
}

// 诊断用:计数口径 —— 确认消息在前端历史里没有对应条目,不计入;
// 摘要块本身是一条 user 消息,照常计入(压缩时它不在被移除的回合里,不影响进度)。
func TestCountHelpersIgnoreAck(t *testing.T) {
	msgs := []map[string]any{agent.SummaryBlock("x"), agent.SummaryAckMessage()}
	if got := countSummaryBlocks(msgs); got != 1 {
		t.Errorf("countSummaryBlocks = %d, want 1", got)
	}
	if got := countFrontMessages(msgs); got != 1 {
		t.Errorf("countFrontMessages = %d, want 1(只数摘要块那条 user,确认消息不计)", got)
	}
	if got := countFrontMessages([]map[string]any{agent.SummaryAckMessage()}); got != 0 {
		t.Errorf("单独的确认消息不应计入历史条数, got %d", got)
	}
}

// TestThresholdCompactionIndependentOfRoundCompact 两套压缩机制各自独立:
// 阈值压缩由引擎在工具调用回合内按上下文占用触发,目的是让当前任务不被超窗打断;
// 关掉轮末压缩(roundCompact,只影响「一轮结束之后」的上下文质量)不能连带关掉它。
// 反向同理:打开轮末压缩也不该改变阈值压缩的产出。
func TestThresholdCompactionIndependentOfRoundCompact(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	srv := fakeSummaryServer(t, "阈值压缩摘要")
	defer srv.Close()

	build := func() []map[string]any {
		return []map[string]any{
			{"role": "user", "content": strings.Repeat("a", 20000)}, // ≈6666 token,会被整块压缩
			{"role": "assistant", "content": "r1"},
			{"role": "user", "content": "第二问"},
			{"role": "assistant", "content": "r2"},
			{"role": "user", "content": "第三问"},
		}
	}
	run := func(roundCompact bool) (int, string, []map[string]any) {
		app := &App{}
		cfg := Settings{TitleModel: "m", RoundCompact: roundCompact}
		messages := build()
		removed, _, summary := app.compactMessages(context.Background(), "ct-threshold", srv.URL, "k", cfg, &messages, 1000)
		return removed, summary, messages
	}

	offRemoved, offSummary, offMsgs := run(false)
	if offRemoved == 0 || offSummary == "" {
		t.Fatalf("轮末压缩关闭时阈值压缩必须照常生效: removed=%d summary=%q", offRemoved, offSummary)
	}
	if countSummaryBlocks(offMsgs) != 1 {
		t.Errorf("阈值压缩后摘要块应只有 1 个, got %d", countSummaryBlocks(offMsgs))
	}
	onRemoved, onSummary, onMsgs := run(true)
	if offRemoved != onRemoved || offSummary != onSummary || len(offMsgs) != len(onMsgs) {
		t.Errorf("轮末压缩开关不应改变阈值压缩行为: off=(removed=%d,summary=%q,msgs=%d) on=(removed=%d,summary=%q,msgs=%d)",
			offRemoved, offSummary, len(offMsgs), onRemoved, onSummary, len(onMsgs))
	}
}
