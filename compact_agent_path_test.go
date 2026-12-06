package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"felix/agent"
)

// scriptedLLM 一个按轮次返回脚本化响应的假 OpenAI 服务,并记录收到的请求体。
type scriptedLLM struct {
	mu       sync.Mutex
	round    int
	bodies   []map[string]any
	replies  []map[string]any // 每次响应里的 message 对象
	fallback map[string]any   // 脚本用完后的响应
}

func (s *scriptedLLM) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		s.bodies = append(s.bodies, body)
		i := s.round
		s.round++
		s.mu.Unlock()
		var msg map[string]any
		if i < len(s.replies) {
			msg = s.replies[i]
		} else if s.fallback != nil {
			msg = s.fallback
		} else {
			msg = map[string]any{"role": "assistant", "content": "完成"}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": msg, "finish_reason": "stop"}},
		})
	}
}

// toolCallMsg 构造带一次工具调用的 assistant 消息。
func toolCallMsg(id, name, args string) map[string]any {
	return map[string]any{
		"role":    "assistant",
		"content": "",
		"tool_calls": []map[string]any{{
			"id": id, "type": "function",
			"function": map[string]any{"name": name, "arguments": args},
		}},
	}
}

// compactTestCtx 构造带模型名与触发原因的压缩上下文(引擎内由 Run 注入)。
func compactTestCtx(t *testing.T, reason string) context.Context {
	t.Helper()
	ctx := context.WithValue(t.Context(), agent.ModelKey, "main-model")
	return agent.WithCompactReason(ctx, reason)
}

// TestCompactUsesSubAgent 阈值路径走压缩子 agent:读段 → 写产物 → 摘要替换历史。
func TestCompactUsesSubAgent(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	// 回合0 塞满工具往返,使确定性瘦身后的文本仍超过 compactDigestDirectMaxTokens,
	// 从而真的调一次模型(否则会命中 0 调用短路路径)。模型的第一个回复是工具调用
	// (正文为空),单次摘要因此返回「空内容」,压缩降级到子 agent —— 这正是要验的路径。
	var msgs []map[string]any
	msgs = append(msgs, map[string]any{"role": "user", "content": "回合0 的需求"})
	for i := 0; i < 10; i++ {
		msgs = append(msgs, map[string]any{"role": "assistant", "content": strings.Repeat("过程正文占位内容。", 200)})
		msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": "tm", "content": strings.Repeat("结果 ", 100)})
	}
	for i := 1; i < 3; i++ {
		msgs = append(msgs, map[string]any{"role": "user", "content": fmt.Sprintf("回合%d 的需求", i)})
		msgs = append(msgs, map[string]any{"role": "assistant", "content": fmt.Sprintf("回合%d 的回复", i)})
	}
	segs, _ := buildCompactSegments(msgs)
	if len(segs) != 1 {
		t.Fatalf("测试前置:段数 = %d, want 1", len(segs))
	}
	chapter, _ := json.Marshal(map[string]any{
		"segments":    []string{segs[0].ID},
		"goal":        "把压缩改成子 agent",
		"constraints": []string{"不要动 README.md"},
		"state":       []string{"沙箱与工具已完成"},
		"openItems":   []string{"接入 loop"},
	})
	srv := httptest.NewServer((&scriptedLLM{replies: []map[string]any{
		toolCallMsg("c1", "read", `{"path":"`+segs[0].Rel()+`"}`),
		toolCallMsg("c2", "write", `{"path":"out/chapter.json","content":`+mustJSON(string(chapter))+`}`),
	}}).handler())
	defer srv.Close()

	removed, covered, summary := app.Compact(compactTestCtx(t, "threshold"), "ct-agent-path", srv.URL, "k", &msgs, 100_000)
	if removed == 0 {
		t.Fatal("应删除被压缩的消息")
	}
	if covered == 0 {
		t.Error("应覆盖前端历史条数")
	}
	if !strings.Contains(summary, "## 目标") || !strings.Contains(summary, "把压缩改成子 agent") {
		t.Errorf("摘要 = %q", summary)
	}
	if len(msgs) == 0 || !isSummaryMessage(msgs[0]) {
		t.Fatalf("压缩后首条应是摘要块, got %#v", msgs[0])
	}
	if !strings.Contains(summary, "不要动 README.md") {
		t.Errorf("约束应保留在摘要里: %q", summary)
	}
}

// TestCompactOverflowUsesSingleShot 溢出路径不套子 agent:只调一次模型,走旧摘要。
func TestCompactOverflowUsesSingleShot(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	var msgs []map[string]any
	for i := 0; i < 4; i++ {
		msgs = append(msgs, map[string]any{"role": "user", "content": fmt.Sprintf("需求%d", i)})
		msgs = append(msgs, map[string]any{"role": "assistant", "content": fmt.Sprintf("回复%d", i)})
	}
	fake := &scriptedLLM{fallback: map[string]any{"role": "assistant", "content": "单次摘要正文"}}
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()

	ctx := compactTestCtx(t, "overflow")
	removed, _, summary := app.Compact(ctx, "ct-overflow", srv.URL, "k", &msgs, 1000)
	if removed == 0 {
		t.Fatal("溢出路径也应压缩")
	}
	if !strings.Contains(summary, "单次摘要正文") {
		t.Errorf("溢出应走单次摘要, got %q", summary)
	}
	if fake.round != 1 {
		t.Errorf("溢出路径模型调用次数 = %d, want 1(不得套子 agent)", fake.round)
	}
	// 一次调用里不应带 tools(单次摘要不带工具)
	if _, ok := fake.bodies[0]["tools"]; ok {
		t.Error("溢出路径的摘要请求不应带 tools")
	}
}

// mustJSON 把字符串转成 JSON 字面量(嵌进 tool 参数用)。
func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
