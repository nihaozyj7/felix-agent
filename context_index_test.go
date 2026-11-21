package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestCollectToolCachePaths(t *testing.T) {
	msgs := []map[string]any{
		{"role": "tool", "content": "[结果已保存] C:\\tmp\\a.txt (共 9000 字符)\n[预览] xxx"},
		{"role": "tool", "content": "[结果已保存] C:\\tmp\\a.txt (共 9000 字符)\n[预览] yyy"}, // 重复路径
		{"role": "tool", "content": "普通结果,没有落盘"},
		{"role": "assistant", "content": "[结果已保存] C:\\tmp\\b.txt (共 10 字符)"},
	}
	got := collectToolCachePaths(msgs)
	if len(got) != 2 {
		t.Fatalf("collectToolCachePaths = %v, want 2 条", got)
	}
	if got[0] != "- C:\\tmp\\a.txt" || got[1] != "- C:\\tmp\\b.txt" {
		t.Fatalf("路径提取不正确: %v", got)
	}

	// 超量时截断到上限
	many := make([]map[string]any, 0, toolCacheIndexMax+5)
	for i := 0; i < toolCacheIndexMax+5; i++ {
		many = append(many, map[string]any{"role": "tool", "content": fmt.Sprintf("[结果已保存] C:\\tmp\\%d.txt (共 1 字符)", i)})
	}
	if n := len(collectToolCachePaths(many)); n != toolCacheIndexMax {
		t.Fatalf("索引条数 = %d, want %d", n, toolCacheIndexMax)
	}

	// 空输入
	if n := len(collectToolCachePaths(nil)); n != 0 {
		t.Fatalf("空输入应返回空索引, got %d", n)
	}
}

// 摘要生成失败时,索引也要作为摘要回传,避免压缩后完全失去「旧内容在哪」的线索
func TestCompactKeepsCacheIndexWhenSummaryFails(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)
	app := &App{}
	cfg := Settings{} // TitleModel 空且 ctx 未带当前模型 → 无摘要,退化为直接丢弃
	convId := "ct-index"

	bigTurn := []map[string]any{
		{"role": "user", "content": "查一下日志"},
		{"role": "assistant", "content": "", "tool_calls": []llmToolCall{{ID: "c1", Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "read", Arguments: "{\"path\":\"log\"}"}}}},
		{"role": "tool", "tool_call_id": "c1", "content": "[结果已保存] C:\\cache\\c1.txt (共 9000 字符)\n[预览] " + strings.Repeat("x", 20000)},
	}
	recent := []map[string]any{
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "r2"},
		{"role": "user", "content": "第三问"},
	}
	messages := append(append([]map[string]any{}, bigTurn...), recent...)

	_, _, summary := app.compactMessages(context.Background(), convId, "", "", cfg, &messages, 1000)
	if !strings.Contains(summary, "C:\\cache\\c1.txt") {
		t.Fatalf("摘要应包含被清理结果的缓存路径, got %q", summary)
	}
}
