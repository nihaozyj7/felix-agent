package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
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

// pagingHandler 模拟一个「真的翻页读段、读完再写产物」的压缩子 agent:
// 它从上一轮 tool 结果里读出「继续读请传 start_line=N」并据此翻页 ——
// 压缩校验要求每个段真被读完,固定脚本读一页就写产物已经过不了。
func pagingHandler(t *testing.T, segRel, chapter string) http.HandlerFunc {
	t.Helper()
	pageRe := regexp.MustCompile(`继续读请传 start_line=(\d+)`)
	var mu sync.Mutex
	round := 0
	return func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		round++
		n := round
		mu.Unlock()
		// 找最后一条工具结果:里面带着「还有 N 行;继续读请传 start_line=X」
		var lastTool string
		if list, ok := body["messages"].([]any); ok {
			for i := len(list) - 1; i >= 0; i-- {
				m, _ := list[i].(map[string]any)
				if m == nil {
					continue
				}
				if role, _ := m["role"].(string); role == "tool" {
					lastTool, _ = m["content"].(string)
					break
				}
			}
		}
		var msg map[string]any
		switch {
		case pageRe.MatchString(lastTool):
			next := pageRe.FindStringSubmatch(lastTool)[1]
			t.Logf("第 %d 轮:翻页 start_line=%s(上一页结果头 %q)", n, next, firstLine(lastTool))
			msg = toolCallMsg(fmt.Sprintf("r%d", n), "read",
				`{"path":`+mustJSON(segRel)+`,"start_line":`+next+`}`)
		case strings.Contains(lastTool, "已移出上下文"),
			strings.Contains(lastTool, "共 ") && !strings.Contains(lastTool, "还有"):
			// 已读到段尾(读完的结果下一轮会被占位)→ 写产物
			t.Logf("第 %d 轮:段已读完,写产物", n)
			msg = toolCallMsg(fmt.Sprintf("w%d", n), "write",
				`{"path":"out/chapter.json","content":`+mustJSON(chapter)+`}`)
		default:
			t.Logf("第 %d 轮:首次读段(上一条工具结果 %q)", n, firstLine(lastTool))
			msg = toolCallMsg("r0", "read", `{"path":`+mustJSON(segRel)+`}`)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": msg, "finish_reason": "stop"}},
		})
	}
}

// firstLine 取字符串第一行(截断),用于测试日志
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len([]rune(s)) > 120 {
		s = string([]rune(s)[:120])
	}
	return s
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
		"constraints": []compactItem{{Text: "不要动 README.md", Sources: []string{segs[0].ID}}},
		"completed":   []compactItem{{Text: "沙箱与工具已完成", Sources: []string{segs[0].ID}}},
		"openItems":   []compactItem{{Text: "接入 loop", Sources: []string{segs[0].ID}}},
	})
	srv := httptest.NewServer(pagingHandler(t, segs[0].Rel(), string(chapter)))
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
