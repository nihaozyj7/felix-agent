package main

/* 「继续」续跑的端到端验证:前端点击继续时把气泡里已完成的工具往返物化成
 * history(assistant 带 tool_calls + tool 结果),prompt 留空重发这条序列。
 * 本测试断言发给模型的首个请求原样带上了这对往返,且没有追加空的 user 消息。 */

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"felix/agent"
)

func TestRunAgentResumeFromToolRoundTrip(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	firstBody := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if firstBody == "" {
			buf := new(strings.Builder)
			_, _ = io.Copy(buf, r.Body)
			firstBody = buf.String()
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		// 直接给出最终正文(工具轮次已由前端带过来,模型无需再调用工具)
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"已完成的步骤已拿到,继续完成剩余工作"}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	dir, _ := settingsDir()
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(dir+"\\settings.json", []byte(`{"apiServer":"`+srv.URL+`","apiKey":"test-key","defaultModel":"mock-model","models":["mock-model"]}`), 0o644)

	tc := agent.ToolCall{ID: "stream-0-0#r0", Type: "function"}
	tc.Function.Name = "ls"
	tc.Function.Arguments = `{"path":"."}`
	history := []ChatMsg{
		{Role: "user", Content: "看下目录"},
		{Role: "assistant", Content: "我先看看目录", ToolCalls: []agent.ToolCall{tc}},
		{Role: "tool", Content: "a.go\nb.go", ToolCallID: "stream-0-0#r0"},
	}

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	a.emitHook = func(StreamEvent) {}
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runAgent(StreamRequest{Prompt: "", ConvId: "test-conv", RequestId: "req-1", History: history, Model: "mock-model"},
			Settings{APIServer: srv.URL, APIKey: "test-key", DefaultModel: "mock-model", Models: []string{"mock-model"}, PermissionMode: "auto"},
			srv.URL, "test-key", "mock-model")
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("续跑请求超时")
	}

	if firstBody == "" {
		t.Fatal("未收到请求")
	}
	var req struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(firstBody), &req); err != nil {
		t.Fatalf("解析请求失败: %v", err)
	}
	if len(req.Messages) != 4 {
		t.Fatalf("消息数 = %d, want 4(system + user + assistant(tool_calls) + tool), body=%s", len(req.Messages), firstBody)
	}
	if req.Messages[2]["role"] != "assistant" {
		t.Fatalf("第 3 条应为 assistant, got %v", req.Messages[2]["role"])
	}
	tcs, ok := req.Messages[2]["tool_calls"].([]any)
	if !ok || len(tcs) != 1 {
		t.Fatalf("assistant 应带 1 个 tool_calls, got %v", req.Messages[2]["tool_calls"])
	}
	if req.Messages[3]["role"] != "tool" || req.Messages[3]["tool_call_id"] != "stream-0-0#r0" {
		t.Errorf("第 4 条应为配对的 tool 结果, got %v", req.Messages[3])
	}
	// 空 prompt 不得追加空的 user 消息(末尾已是 tool,模型直接从工具结果续跑)
	for i, m := range req.Messages {
		if m["role"] == "user" && i > 1 {
			t.Errorf("第 %d 条出现了多余的 user 消息: %v", i, m)
		}
	}
}
