package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"felix/agent"
)

// 压缩重组(B01 回归):阶段①占位化过的回合被阶段②整回合同次移除时,
// 同一条消息不能被重复计入 removedMsgs——曾让 `len(msgs)-len(removedMsgs)+2`
// 变成负容量,make 直接 panic。
func TestCompactPrunedTurnsRemovedInSamePass(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := &App{}
	var msgs []map[string]any
	for ti := 0; ti < 3; ti++ {
		msgs = append(msgs, map[string]any{"role": "user", "content": fmt.Sprintf("旧问题%d", ti)})
		// 前 3 个工具往返:结果超长且占位文本仍 ≥ pruneMinChars,推进两次占位化路径。
		for k := 0; k < 3; k++ {
			id := fmt.Sprintf("big-%d-%d", ti, k)
			msgs = append(msgs,
				map[string]any{"role": "assistant", "content": "", "tool_calls": []agent.ToolCall{mkToolCall(id)}},
				bigToolMsg(id, repruneToolResult()))
		}
		// 补足到 37 条消息,让阶段①b(单回合尾部保留 30 条)也覆盖到前面的长结果。
		for k := 0; k < 15; k++ {
			id := fmt.Sprintf("small-%d-%d", ti, k)
			msgs = append(msgs,
				map[string]any{"role": "assistant", "content": "", "tool_calls": []agent.ToolCall{mkToolCall(id)}},
				bigToolMsg(id, "ok"))
		}
	}
	// 最近两个回合保底保留
	msgs = append(msgs,
		map[string]any{"role": "user", "content": "最近一问"},
		map[string]any{"role": "assistant", "content": "最近一答"},
		map[string]any{"role": "user", "content": "当前一问"},
		map[string]any{"role": "assistant", "content": "当前一答"},
	)
	total := len(msgs)
	// ctxLimit=1 → 目标线 0:阶段①a/①b 全部触发,阶段② 把旧回合整块移除。
	removed, covered, _ := app.compactMessages(context.Background(), "ct-reprune", "", "", Settings{}, &msgs, 1)
	if removed != total-4 {
		t.Errorf("removed = %d, want %d(3 个旧回合共 %d 条,保留最近 4 条)", removed, total-4, total-4)
	}
	if len(msgs) != 6 {
		t.Fatalf("压缩后消息数 = %d, want 6(摘要块 + 确认 + 保留的 4 条最近消息)", len(msgs))
	}
	if covered != 3 {
		t.Errorf("coveredFront = %d, want 3(每个旧回合 1 条 user)", covered)
	}
	if !isSummaryMessage(msgs[0]) || !agent.IsSummaryAck(msgs[1]) {
		t.Fatalf("前两条应为摘要块 + 固定确认, got %v / %v", msgs[0], msgs[1])
	}
	if msgs[2]["content"] != "最近一问" {
		t.Errorf("压缩后应从保底回合开始, got %v", msgs[2]["content"])
	}
}

// repruneToolResult 生成一条占位后正文长度仍 ≥ pruneMinChars 的工具结果:
// 200 字首行 + 长缓存路径行(占位文本会原样保留这两段)。
func repruneToolResult() string {
	return strings.Repeat("x", 260) + "\n" +
		"[结果已保存] C:\\tmp\\" + strings.Repeat("p", 90) + ".txt (共 9999 字符)\n" +
		strings.Repeat("y", 600)
}

// 同一任务内连续两次压缩:覆盖条数逐次累加,新摘要接在旧摘要尾部(缓存前缀保留),
// 而不是把旧摘要丢掉或回到过期版本。
func TestCompactTwiceCoverageAndSummaryConsistency(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	srv := fakeSummaryServer(t, "摘要甲")
	defer srv.Close()
	app := &App{}
	cfg := Settings{TitleModel: "fake-summary"}
	convId := "ct-twice"

	messages := []map[string]any{
		{"role": "user", "content": strings.Repeat("a", 4000)}, // ≈1000 token
		{"role": "assistant", "content": "r1"},
		{"role": "user", "content": "q2"},
		{"role": "assistant", "content": "a2"},
		{"role": "user", "content": "q3"},
	}
	removed1, covered1, summary1 := app.compactMessages(context.Background(), convId, srv.URL, "k", cfg, &messages, 1000)
	if removed1 == 0 || covered1 != 2 {
		t.Fatalf("第一次压缩 removed=%d covered=%d, want >0 / 2", removed1, covered1)
	}
	if summary1 != "摘要甲" {
		t.Fatalf("第一次摘要 = %q, want 摘要甲", summary1)
	}
	if len(messages) < 3 || !isSummaryMessage(messages[0]) || !agent.IsSummaryAck(messages[1]) {
		t.Fatalf("第一次压缩后应以摘要块 + 确认开头, got %v", messages[:2])
	}

	// 同一任务继续跑:新增一个回合后再次越线压缩
	messages = append(messages,
		map[string]any{"role": "user", "content": strings.Repeat("b", 4000)},
		map[string]any{"role": "assistant", "content": "r4"},
	)
	removed2, covered2, summary2 := app.compactMessages(context.Background(), convId, srv.URL, "k", cfg, &messages, 1000)
	if removed2 == 0 || covered2 != 2 {
		t.Fatalf("第二次压缩 removed=%d covered=%d, want >0 / 2", removed2, covered2)
	}
	if !strings.HasPrefix(summary2, "摘要甲") || !strings.Contains(summary2, compactionAppendHeader) {
		t.Fatalf("第二次摘要应保留旧摘要并追加新段, got %q", summary2)
	}
	if !isSummaryMessage(messages[0]) || !strings.HasPrefix(messages[0]["content"].(string), agent.SummaryMsgPrefix+"\n摘要甲") {
		t.Fatalf("写回的摘要块应以旧摘要开头, got %v", messages[0])
	}
	if !agent.IsSummaryAck(messages[1]) {
		t.Fatalf("摘要块后应紧跟固定确认, got %v", messages[1])
	}
}

// 占位文本不得被再次占位化:否则 removedMsgs 里会出现同一消息的多个副本
// (工具结果的缓存路径与原型文本也会被二次改写)。
func TestPruneToolResultsSkipsAlreadyPruned(t *testing.T) {
	turn := []map[string]any{
		{"role": "user", "content": "读大文件"},
		{"role": "assistant", "content": "", "tool_calls": []agent.ToolCall{mkToolCall("c1")}},
		bigToolMsg("c1", repruneToolResult()),
	}
	kept, _, pruned := pruneToolResults(turn)
	if len(pruned) != 1 {
		t.Fatalf("第一次占位化应命中 1 条, got %d", len(pruned))
	}
	placeholder, _ := kept[2]["content"].(string)
	if len([]rune(placeholder)) < pruneMinChars {
		t.Fatalf("测试素材的占位文本应 ≥ %d 字符, got %d", pruneMinChars, len([]rune(placeholder)))
	}
	kept2, saved, pruned2 := pruneToolResults(kept)
	if len(pruned2) != 0 || saved != 0 {
		t.Fatalf("占位文本被二次占位化: pruned=%d saved=%d", len(pruned2), saved)
	}
	if got, _ := kept2[2]["content"].(string); got != placeholder {
		t.Errorf("占位文本被改写:\n got %q\nwant %q", got, placeholder)
	}
}
