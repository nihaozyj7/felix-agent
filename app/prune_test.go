package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// mkToolCall 构造一个最小 tool_call(占位化只看结构,不看参数)。
func mkToolCall(id string) agent.ToolCall {
	tc := agent.ToolCall{ID: id, Type: "function"}
	tc.Function.Name = "read"
	tc.Function.Arguments = "{}"
	return tc
}

// bigToolMsg 生成一条超过 pruneMinChars 的 tool 消息。
func bigToolMsg(id, content string) map[string]any {
	return map[string]any{"role": "tool", "tool_call_id": id, "content": content}
}

// TestPruneToolResultsKeepsStructure 占位化后结构不变,正文显著缩短且带路径。
func TestPruneToolResultsKeepsStructure(t *testing.T) {
	turn := []map[string]any{
		{"role": "user", "content": "读一下这个大文件"},
		{"role": "assistant", "tool_calls": []agent.ToolCall{mkToolCall("c1")}},
		bigToolMsg("c1", "[结果已保存] C:\\tmp\\x.txt (共 9000 字符)\n[预览] "+strings.Repeat("x", 9000)),
		{"role": "assistant", "content": "看完了"},
	}
	kept, saved, pruned := pruneToolResults(turn)
	if saved <= 0 {
		t.Fatal("应省下 token")
	}
	if len(kept) != len(turn) {
		t.Fatalf("消息条数应保持不变(结构合法), got %d, want %d", len(kept), len(turn))
	}
	if len(pruned) != 1 {
		t.Fatalf("pruned = %d, want 1", len(pruned))
	}
	if _, has := kept[1]["tool_calls"]; !has {
		t.Fatal("assistant(tool_calls) 不应被删除")
	}
	if kept[2]["tool_call_id"] != "c1" {
		t.Fatalf("tool_call_id 丢失: %v", kept[2]["tool_call_id"])
	}
	content, _ := kept[2]["content"].(string)
	if len([]rune(content)) > pruneMinChars {
		t.Fatalf("占位文本过长: %d 字符", len([]rune(content)))
	}
	if !strings.Contains(content, "旧工具结果已清理") {
		t.Fatalf("缺占位标记: %q", content)
	}
	if !strings.Contains(content, agent.ToolCachePathPrefix) {
		t.Fatalf("占位文本应保留缓存路径: %q", content)
	}
	if orig, _ := turn[2]["content"].(string); len([]rune(orig)) <= pruneMinChars {
		t.Fatal("原始消息不应被就地改写")
	}
}

// TestPruneToolResultsSkipsShort 短结果不占位化。
func TestPruneToolResultsSkipsShort(t *testing.T) {
	turn := []map[string]any{
		{"role": "user", "content": "q"},
		{"role": "assistant", "tool_calls": []agent.ToolCall{mkToolCall("c1")}},
		bigToolMsg("c1", "很短的结果"),
	}
	kept, saved, pruned := pruneToolResults(turn)
	if saved != 0 || len(pruned) != 0 {
		t.Fatalf("短结果不应占位化, saved=%d pruned=%d", saved, len(pruned))
	}
	if kept[2]["content"] != "很短的结果" {
		t.Fatalf("短结果被改动: %v", kept[2]["content"])
	}
}

// TestPruneToolResultsFallbackDrops 无 tool_calls 结构的回合回退为整组删除策略:
// 这类回合里的孤立 tool 消息不会被占位化(否则会留下半截结构),也不会被改动。
func TestPruneToolResultsFallbackDrops(t *testing.T) {
	turn := []map[string]any{
		{"role": "user", "content": "q"},
		bigToolMsg("c1", strings.Repeat("y", 2000)),
		{"role": "assistant", "content": "答"},
	}
	kept, saved, pruned := pruneToolResults(turn)
	if saved != 0 || len(pruned) != 0 {
		t.Fatalf("无 tool_calls 的回合不应占位化, saved=%d pruned=%d", saved, len(pruned))
	}
	if len(kept) != len(turn) {
		t.Fatalf("kept = %d, want %d", len(kept), len(turn))
	}
}

// TestCompactPlaceholderKeepsSequence 压缩后序列仍合法:每条 tool 都能找到
// 对应 tool_call_id 的 assistant(tool_calls)。
func TestCompactPlaceholderKeepsSequence(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := &App{}
	messages := []map[string]any{
		{"role": "user", "content": "第一问"},
		{"role": "assistant", "tool_calls": []agent.ToolCall{mkToolCall("c1")}},
		bigToolMsg("c1", "[结果已保存] C:\\tmp\\a.txt (共 12000 字符)\n"+strings.Repeat("z", 12000)),
		{"role": "assistant", "content": "答一"},
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "答二"},
		{"role": "user", "content": "第三问"},
	}
	removed, _, _ := app.compactMessages(t.Context(), "ct-prune", "", "", Settings{}, &messages, 800)
	if removed == 0 {
		t.Fatal("应触发免费裁剪")
	}
	ids := map[string]bool{}
	for _, m := range messages {
		if role, _ := m["role"].(string); role == "assistant" {
			switch tcs := m["tool_calls"].(type) {
			case []agent.ToolCall:
				for _, tc := range tcs {
					ids[tc.ID] = true
				}
			}
		}
	}
	for _, m := range messages {
		if role, _ := m["role"].(string); role == "tool" {
			id, _ := m["tool_call_id"].(string)
			if !ids[id] {
				t.Fatalf("tool 消息 %q 找不到对应的 tool_calls", id)
			}
		}
	}
}
