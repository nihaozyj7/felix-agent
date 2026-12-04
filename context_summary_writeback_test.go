package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"felix/agent"
)

// countSummaryBlocks 统计消息序列里的摘要块数量(诊断「写回后出现两段摘要」)。
func countSummaryBlocks(msgs []map[string]any) int {
	n := 0
	for _, m := range msgs {
		if isSummaryMessage(m) {
			n++
		}
	}
	return n
}

// TestCompactWritesSummaryBack R16:新生成的摘要要写回 messages 首部,
// 同一次 Run 的后续轮次直接携带摘要,而不是「只删不摘」。
func TestCompactWritesSummaryBack(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	srv := fakeSummaryServer(t, "旧对话摘要要点")
	defer srv.Close()

	app := &App{}
	cfg := Settings{TitleModel: "m"}
	messages := []map[string]any{
		{"role": "user", "content": strings.Repeat("a", 20000)}, // ≈6666 token,会被整块压缩
		{"role": "assistant", "content": "r1"},
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "r2"},
		{"role": "user", "content": "第三问"},
	}
	removed, _, summary := app.compactMessages(context.Background(), "ct-writeback", srv.URL, "k", cfg, &messages, 1000)
	if removed == 0 || summary == "" {
		t.Fatalf("用例应触发整回合压缩并生成摘要: removed=%d summary=%q", removed, summary)
	}
	// 摘要块之后紧跟固定的 assistant 确认,用户消息保持独立一条(B 方案):
	// 摘要+ack / 第二问 / r2 / 第三问
	if len(messages) != 5 {
		t.Fatalf("压缩后消息数 = %d, want 5, msgs=%v", len(messages), messages)
	}
	if !isSummaryMessage(messages[0]) {
		t.Fatalf("首条应为摘要块, got %v", messages[0])
	}
	content, _ := messages[0]["content"].(string)
	if !strings.Contains(content, "旧对话摘要要点") {
		t.Errorf("摘要块应包含生成的摘要, got %q", content)
	}
	if strings.Contains(content, "第二问") {
		t.Errorf("摘要块不应吞掉用户消息(摘要与用户输入必须是两条独立消息), got %q", content)
	}
	if !agent.IsSummaryAck(messages[1]) {
		t.Errorf("摘要块之后应为固定 assistant 确认, got %v", messages[1])
	}
	if msgs := messages[2:]; msgs[0]["content"] != "第二问" || msgs[1]["content"] != "r2" || msgs[2]["content"] != "第三问" {
		t.Errorf("最近回合应完整保留且用户消息独立, got %v", msgs)
	}
	for _, m := range messages {
		if c, _ := m["content"].(string); strings.HasPrefix(c, strings.Repeat("a", 100)) {
			t.Error("被压缩的旧用户消息不应残留")
		}
	}
	if countSummaryBlocks(messages) != 1 {
		t.Errorf("摘要块应只有 1 个, got %d", countSummaryBlocks(messages))
	}
}

// TestCompactReplacesOldSummaryBlock 已有旧摘要块时:新摘要合并旧摘要后写回,
// 不出现两段摘要、也不把旧摘要原文重复一遍。
func TestCompactReplacesOldSummaryBlock(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	srv := fakeSummaryServer(t, "第二段摘要")
	defer srv.Close()

	app := &App{}
	cfg := Settings{TitleModel: "m"}
	messages := []map[string]any{
		{"role": "user", "content": agent.SummaryMsgPrefix + "\n第一段摘要"},
		{"role": "user", "content": strings.Repeat("a", 20000)},
		{"role": "assistant", "content": "r1"},
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "r2"},
		{"role": "user", "content": "第三问"},
	}
	if _, _, summary := app.compactMessages(context.Background(), "ct-replace", srv.URL, "k", cfg, &messages, 1000); summary == "" {
		t.Fatal("应生成非空摘要")
	}
	if countSummaryBlocks(messages) != 1 {
		t.Fatalf("压缩后摘要块应只有 1 个, got %d, msgs=%v", countSummaryBlocks(messages), messages)
	}
	content, _ := messages[0]["content"].(string)
	if !strings.HasPrefix(content, agent.SummaryMsgPrefix) {
		t.Fatalf("首条应为摘要块, got %q", content)
	}
	if !strings.Contains(content, "第一段摘要") || !strings.Contains(content, "第二段摘要") {
		t.Errorf("摘要块应同时包含旧摘要与新追加段, got %q", content)
	}
	if strings.Count(content, "第一段摘要") != 1 {
		t.Errorf("旧摘要不应重复, got %q", content)
	}
}

// TestCompactFreePruneKeepsOldSummary R16 回归:已有旧摘要时,如果本轮只做免费裁剪
// (阶段①把占用压到目标线以内,阶段② 没有整块移除、不调摘要模型),重组不能把旧摘要
// 顶掉——此时 summary 只是本轮新收集的工具缓存路径索引,必须接在旧摘要尾部一起回写。
func TestCompactFreePruneKeepsOldSummary(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := &App{}
	messages := []map[string]any{
		{"role": "user", "content": agent.SummaryMsgPrefix + "\n第一段摘要"},
		{"role": "user", "content": "开始任务"},
	}
	// 单个回合 41 条(1 条 user + 20 组工具往返),超过 compactIntraTurnKeepMsgs,
	// 阶段①b 会占位化最前面 5 个工具的旧结果;占用随之降到目标线以内,阶段② 不再整块移除。
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("call_%d", i)
		messages = append(messages,
			map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
				map[string]any{"id": id, "type": "function", "function": map[string]any{"name": "read", "arguments": `{"path":"x"}`}},
			}},
			map[string]any{"role": "tool", "tool_call_id": id,
				"content": "[结果已保存] C:\\tmp\\cache\\r.txt (共 4000 字符)\n" + strings.Repeat("z", 4000)},
		)
	}
	removed, _, summary := app.compactMessages(context.Background(), "ct-freeprune", "", "", Settings{}, &messages, 2000)
	if removed == 0 {
		t.Fatalf("用例应触发免费裁剪: removed=%d", removed)
	}
	if !strings.Contains(summary, "第一段摘要") || !strings.Contains(summary, "工具结果缓存") {
		t.Fatalf("本轮 summary 应是「旧摘要 + 缓存索引」, got %q", summary)
	}
	if countSummaryBlocks(messages) != 1 {
		t.Fatalf("摘要块应只有 1 个, got %d", countSummaryBlocks(messages))
	}
	all := ""
	for _, m := range messages {
		if c, _ := m["content"].(string); c != "" {
			all += c + "\n"
		}
	}
	if !strings.Contains(all, "第一段摘要") {
		t.Error("纯免费裁剪后旧摘要不应从 messages 里消失")
	}
	if !strings.Contains(all, "工具结果缓存") {
		t.Error("本轮的缓存路径索引应写回 messages")
	}
}

// TestCompactKeepsOldSummaryWhenGenerationFails 摘要生成失败:保留旧摘要块,
// 不回写空摘要、也不丢失旧信息。
func TestCompactKeepsOldSummaryWhenGenerationFails(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	app := &App{}
	cfg := Settings{TitleModel: "m"}
	messages := []map[string]any{
		{"role": "user", "content": agent.SummaryMsgPrefix + "\n第一段摘要"},
		{"role": "user", "content": strings.Repeat("a", 20000)},
		{"role": "assistant", "content": "r1"},
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "r2"},
		{"role": "user", "content": "第三问"},
	}
	removed, _, _ := app.compactMessages(context.Background(), "ct-keepold", srv.URL, "k", cfg, &messages, 1000)
	if removed == 0 {
		t.Fatal("用例应触发压缩")
	}
	if countSummaryBlocks(messages) != 1 {
		t.Fatalf("摘要块应只有 1 个, got %d", countSummaryBlocks(messages))
	}
	content, _ := messages[0]["content"].(string)
	if !strings.Contains(content, "第一段摘要") {
		t.Errorf("摘要生成失败时应保留旧摘要, got %q", content)
	}
}
