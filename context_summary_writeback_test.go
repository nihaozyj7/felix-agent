package main

import (
	"context"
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
	// 摘要块与紧随的 user 消息会被 MergeAdjacentUsers 合并(既有行为,见 R17),
	// 故这里是 3 条:摘要+第二问 / r2 / 第三问
	if len(messages) != 3 {
		t.Fatalf("压缩后消息数 = %d, want 3, msgs=%v", len(messages), messages)
	}
	if !isSummaryMessage(messages[0]) {
		t.Fatalf("首条应为摘要块, got %v", messages[0])
	}
	content, _ := messages[0]["content"].(string)
	if !strings.Contains(content, "旧对话摘要要点") {
		t.Errorf("摘要块应包含生成的摘要, got %q", content)
	}
	if !strings.Contains(content, "第二问") {
		t.Errorf("摘要块应与紧随的 user 消息合并(既有行为), got %q", content)
	}
	if msgs := messages[1:]; msgs[0]["content"] != "r2" || msgs[1]["content"] != "第三问" {
		t.Errorf("最近回合应完整保留, got %v", msgs)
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
