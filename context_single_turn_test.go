package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// singleTurnMessages 构造单用户回合的长工具循环:
// user + rounds × (assistant(tool_calls) + tool 结果) + 最终 assistant 正文。
func singleTurnMessages(rounds int, toolBody string) []map[string]any {
	msgs := []map[string]any{{"role": "user", "content": "修复物理引擎的接触滑动问题"}}
	for i := 0; i < rounds; i++ {
		id := "call_" + strings.Repeat("x", 1) + string(rune('a'+i%26)) + string(rune('0'+i/26))
		msgs = append(msgs, map[string]any{
			"role": "assistant", "content": "",
			"tool_calls": []llmToolCall{{ID: id, Type: "function", Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: "read", Arguments: `{"path":"physics.go"}`}}},
		})
		msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": id, "content": toolBody})
	}
	msgs = append(msgs, map[string]any{"role": "assistant", "content": "已完成修复"})
	return msgs
}

// assertToolPairsIntact 校验每条 tool 消息都能找到对应 tool_call_id 的 assistant(tool_calls)。
func assertToolPairsIntact(t *testing.T, msgs []map[string]any) {
	t.Helper()
	ids := map[string]bool{}
	for _, m := range msgs {
		if role, _ := m["role"].(string); role == "assistant" {
			if tcs, ok := m["tool_calls"].([]agent.ToolCall); ok {
				for _, tc := range tcs {
					ids[tc.ID] = true
				}
			}
		}
	}
	for _, m := range msgs {
		if role, _ := m["role"].(string); role == "tool" {
			id, _ := m["tool_call_id"].(string)
			if !ids[id] {
				t.Fatalf("tool 消息 %q 找不到对应 tool_calls(序列非法)", id)
			}
		}
	}
}

// TestCompactSingleTurnLongLoop R14:整段对话只有一个用户回合时,免费裁剪也必须生效
// (旧实现先按「可整块压缩的回合数」早退,removed=0,单回合长循环只能等上游 400)。
func TestCompactSingleTurnLongLoop(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := &App{}

	toolBody := strings.Repeat("tool-output-line\n", 176) // ≈3000 字符
	messages := singleTurnMessages(24, toolBody)
	beforeLen := len(messages)

	removed, covered, summary := app.compactMessages(t.Context(), "ct-single", "", "", Settings{}, &messages, 1000)
	if removed == 0 {
		t.Fatal("单回合长循环应能免费裁剪, removed = 0(旧行为:早退后什么也不做)")
	}
	if covered != 0 {
		t.Errorf("免费裁剪不覆盖前端历史, covered = %d, want 0", covered)
	}
	if summary != "" {
		t.Errorf("没有整块移除回合且无模型,不应产摘要, got %q", summary)
	}
	if len(messages) != beforeLen {
		t.Fatalf("占位化不应改变消息条数: %d → %d", beforeLen, len(messages))
	}
	assertToolPairsIntact(t, messages)

	// 尾部 compactIntraTurnKeepMsgs 条消息保留原文,更早的工具结果被占位化
	prunedCount, keptCount := 0, 0
	for i, m := range messages {
		if role, _ := m["role"].(string); role != "tool" {
			continue
		}
		c, _ := m["content"].(string)
		if strings.Contains(c, "旧工具结果已清理") {
			prunedCount++
			if i >= len(messages)-compactIntraTurnKeepMsgs {
				t.Errorf("最近 %d 条内的工具结果不应被占位化(i=%d)", compactIntraTurnKeepMsgs, i)
			}
		} else {
			keptCount++
		}
	}
	if prunedCount == 0 || keptCount == 0 {
		t.Fatalf("应新旧结果混合: pruned=%d kept=%d", prunedCount, keptCount)
	}
}

// TestCompactNoFalsePositive 没有可压缩内容时必须返回 removed=0,
// 不能「假压缩」:报个 removed 数却什么都没变,让上层误以为上下文已处理。
func TestCompactNoFalsePositive(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := &App{}

	// 单回合、工具结果都很短(< pruneMinChars),既无整块回合可删、也无长结果可占位化
	messages := singleTurnMessages(24, "ok")
	before := append([]map[string]any{}, messages...)

	removed, covered, summary := app.compactMessages(t.Context(), "ct-fake", "", "", Settings{}, &messages, 1)
	if removed != 0 || covered != 0 || summary != "" {
		t.Fatalf("无可压缩内容时不应报压缩: removed=%d covered=%d summary=%q", removed, covered, summary)
	}
	if len(messages) != len(before) {
		t.Fatalf("消息条数被改动: %d → %d", len(before), len(messages))
	}
	for i := range messages {
		if messages[i]["content"] != before[i]["content"] {
			t.Fatalf("第 %d 条消息内容被改动", i)
		}
	}
}
