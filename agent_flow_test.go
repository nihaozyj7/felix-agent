package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// 集成:模拟供应商完整两轮流(第一轮 content+工具调用 → 工具执行 → 第二轮 content),
// 验证前端收到的 done.Content 是否包含全部内容(复现"第一条消息被吞")。
func TestRunAgentFirstMessageNotSwallowed(t *testing.T) {
	// 隔离 APPDATA(工作区/设置)
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		round++
		if round == 1 {
			// 第一轮:说明文字 + ls 工具调用
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"好的，我先看一下目录","reasoning_content":""}}]}

`)
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ls","arguments":""}}]}}]}

`)
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\".\"}"}}]}}]}

`)
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}

`)
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		// 第二轮:最终正文
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"这是目录内容。","reasoning_content":""}}]}

`)
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}

`)
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":20}}

`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	// 预写设置(指向 mock 服务器,模型名避开 thinking 规则)
	dir, _ := settingsDir()
	cfg := `{"apiServer":"` + srv.URL + `","apiKey":"test-key","defaultModel":"mock-model","models":["mock-model"]}`
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(dir+"\\settings.json", []byte(cfg), 0o644)

	a := &App{ctx: context.Background(), streams: map[string]context.CancelFunc{}, toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	var doneEv *StreamEvent
	var chunkText strings.Builder
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "text_delta" {
			chunkText.WriteString(ev.Delta)
		}
		if ev.Kind == "done" {
			d := ev
			doneEv = &d
		}
	}

	a.runAgent(StreamRequest{Prompt: "看下目录", ConvId: "test-conv", RequestId: "req-1", History: nil, Model: "mock-model"}, Settings{APIServer: srv.URL, APIKey: "test-key", DefaultModel: "mock-model", Models: []string{"mock-model"}, PermissionMode: "auto"}, srv.URL, "test-key", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	if doneEv == nil {
		t.Fatal("未收到 done 事件")
	}
	if !strings.Contains(doneEv.Content, "好的，我先看一下目录") {
		t.Errorf("done.Content 缺少第一轮文字, got: %q", doneEv.Content)
	}
	if !strings.Contains(doneEv.Content, "这是目录内容。") {
		t.Errorf("done.Content 缺少第二轮文字, got: %q", doneEv.Content)
	}
	if !strings.Contains(chunkText.String(), "好的，我先看一下目录") {
		t.Errorf("chunk 流缺少第一轮文字, got: %q", chunkText.String())
	}
}

// 集成:工具调用后的续轮请求,assistant 消息必须完整回传 reasoning_content
// (DeepSeek thinking 模式要求,否则 API 返回 400;复现 agent.go assistantMsg 漏带该字段)。
func TestRunAgentEchoesReasoningContent(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	const think = "先分析目录结构"
	round := 0
	var secondBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		round++
		if round == 1 {
			// 第一轮:带 reasoning_content 的正文 + ls 工具调用
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":"我来看看","reasoning_content":%q}}]}`+"\n\n", think)
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ls","arguments":""}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\".\"}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		// 第二轮:记录请求体并返回最终正文
		buf := new(strings.Builder)
		_, _ = io.Copy(buf, r.Body)
		secondBody = buf.String()
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"完成","reasoning_content":""}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	// 预写设置(指向 mock 服务器,模型名避开 thinking 规则)
	dir, _ := settingsDir()
	cfg := `{"apiServer":"` + srv.URL + `","apiKey":"test-key","defaultModel":"mock-model","models":["mock-model"]}`
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(dir+"\\settings.json", []byte(cfg), 0o644)

	a := &App{ctx: context.Background(), streams: map[string]context.CancelFunc{}, toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	a.emitHook = func(StreamEvent) {}
	a.runAgent(StreamRequest{Prompt: "看下目录", ConvId: "test-conv", RequestId: "req-1", History: nil, Model: "mock-model"}, Settings{APIServer: srv.URL, APIKey: "test-key", DefaultModel: "mock-model", Models: []string{"mock-model"}, PermissionMode: "auto"}, srv.URL, "test-key", "mock-model")

	if secondBody == "" {
		t.Fatal("未收到第二轮请求")
	}
	var req struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(secondBody), &req); err != nil {
		t.Fatalf("解析第二轮请求失败: %v", err)
	}
	found := false
	for _, m := range req.Messages {
		if m["role"] == "assistant" {
			if rc, ok := m["reasoning_content"].(string); ok && rc == think {
				found = true
				break
			}
		}
	}
	if !found {
		t.Errorf("第二轮请求的 assistant 消息缺少 reasoning_content=%q, body=%s", think, secondBody)
	}
}
