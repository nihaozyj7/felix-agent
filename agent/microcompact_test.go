package agent

import (
	"strings"
	"testing"
)

// toolMsg 构造一条 tool 结果消息(长度可控)。
func toolMsg(id, content string) map[string]any {
	return map[string]any{"role": "tool", "tool_call_id": id, "content": content}
}

// assistantCall 构造一条带 tool_calls 的 assistant 消息。
func assistantCall(id, name, args string) map[string]any {
	var tc ToolCall
	tc.ID = id
	tc.Function.Name = name
	tc.Function.Arguments = args
	return map[string]any{"role": "assistant", "content": "", "tool_calls": []ToolCall{tc}}
}

func longText(n int) string {
	return "第一行线索\n" + strings.Repeat("内容", n)
}

// TestPruneOldToolResultsBatch 候选不足 minBatch 时不改,达到后整批占位化。
func TestPruneOldToolResultsBatch(t *testing.T) {
	build := func(k int) []map[string]any {
		msgs := []map[string]any{}
		for i := 0; i < k; i++ {
			id := "c" + string(rune('a'+i))
			msgs = append(msgs, assistantCall(id, "read", `{"path":"a.go"}`))
			msgs = append(msgs, toolMsg(id, longText(1200)))
		}
		return msgs
	}
	// 2 条候选:不动
	msgs := build(2)
	if n, _ := pruneOldToolResults(msgs, len(msgs), 3); n != 0 {
		t.Fatalf("候选不足 minBatch 时不应清理, got %d", n)
	}
	if !strings.HasPrefix(msgs[1]["content"].(string), "第一行线索") {
		t.Fatalf("未达批量阈值时内容应保持原样")
	}
	// 3 条候选:整批清理
	msgs = build(3)
	n, saved := pruneOldToolResults(msgs, len(msgs), 3)
	if n != 3 || saved <= 0 {
		t.Fatalf("pruned=%d saved=%d, want 3 且 saved>0", n, saved)
	}
	for i := 1; i < len(msgs); i += 2 {
		got := msgs[i]["content"].(string)
		if !strings.HasPrefix(got, microCompactMark) {
			t.Fatalf("第 %d 条应被占位化, got %q", i, got)
		}
		if !strings.Contains(got, "read") || !strings.Contains(got, "a.go") {
			t.Fatalf("占位文本应带工具名与参数, got %q", got)
		}
	}
	// 二次调用:已清理的不重复处理
	if n, _ := pruneOldToolResults(msgs, len(msgs), 1); n != 0 {
		t.Fatalf("已清理的内容不应被再次处理, got %d", n)
	}
}

// TestPruneOldToolResultsKeepsShort 短结果与最近轮次不动。
func TestPruneOldToolResultsKeepsShort(t *testing.T) {
	msgs := []map[string]any{}
	for i := 0; i < 4; i++ {
		id := "c" + string(rune('a'+i))
		msgs = append(msgs, assistantCall(id, "ls", `{}`))
		msgs = append(msgs, toolMsg(id, "短结果"))
	}
	if n, _ := pruneOldToolResults(msgs, len(msgs), 1); n != 0 {
		t.Fatalf("短结果不应被占位, got %d", n)
	}
	// upto 只覆盖前半:后半保持原样
	msgs = []map[string]any{}
	for i := 0; i < 6; i++ {
		id := "c" + string(rune('a'+i))
		msgs = append(msgs, assistantCall(id, "read", `{"path":"b.go"}`))
		msgs = append(msgs, toolMsg(id, longText(1200)))
	}
	upto := 6 // 前 3 组
	n, _ := pruneOldToolResults(msgs, upto, 1)
	if n != 3 {
		t.Fatalf("只应清理 upto 之前的 3 条, got %d", n)
	}
	for i := upto; i < len(msgs); i++ {
		if role, _ := msgs[i]["role"].(string); role == "tool" {
			if strings.HasPrefix(msgs[i]["content"].(string), microCompactMark) {
				t.Fatalf("upto 之后的消息不应被清理(最近轮次必须保持完整)")
			}
		}
	}
}

// TestPruneOldToolResultsKeepsPairs assistant(tool_calls) 与 tool 结果必须成对保留。
func TestPruneOldToolResultsKeepsPairs(t *testing.T) {
	msgs := []map[string]any{}
	for i := 0; i < 3; i++ {
		id := "c" + string(rune('a'+i))
		msgs = append(msgs, assistantCall(id, "grep", `{"pattern":"x"}`))
		msgs = append(msgs, toolMsg(id, longText(1200)))
	}
	before := len(msgs)
	if n, _ := pruneOldToolResults(msgs, len(msgs), 1); n != 3 {
		t.Fatalf("应清理 3 条, got %d", n)
	}
	if len(msgs) != before {
		t.Fatalf("消息条数不应变化: before=%d after=%d", before, len(msgs))
	}
	for i := 0; i < len(msgs); i += 2 {
		tcs, ok := msgs[i]["tool_calls"].([]ToolCall)
		if !ok || len(tcs) == 0 {
			t.Fatalf("第 %d 条 assistant 的 tool_calls 被破坏", i)
		}
		if msgs[i+1]["tool_call_id"] != tcs[0].ID {
			t.Fatalf("第 %d 组 tool_call_id 与 tool_calls 不再对应", i)
		}
	}
}
