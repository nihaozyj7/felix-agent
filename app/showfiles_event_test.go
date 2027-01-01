package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

/* ================= show_files 附件随 tool_result 事件下发 =================
 *
 * 模型调用 show_files 后,引擎要把该调用登记的文件挂到它自己的 tool_result 事件上
 * (前端据此渲染文件卡片)。这条链路跨「工具 handler → 引擎 → 事件」三层,
 * 只用单测工具本身测不出来,故在此跑一次完整的两轮 agent 会话。
 */

func TestShowFilesAttachmentsOnToolResult(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	ws, err := workspaceFor("test-conv")
	if err != nil || ws == "" {
		t.Fatalf("工作区不可用: %v", err)
	}
	deck := filepath.Join(ws, "deck.pptx")
	if err := os.WriteFile(deck, []byte("pptx"), 0o644); err != nil {
		t.Fatal(err)
	}

	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		round++
		if round == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"PPT 做好了。"}}]}

`)
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_sf","type":"function","function":{"name":"show_files","arguments":""}}]}}]}

`)
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"files\":[\"deck.pptx\"],\"intro\":\"给你的 PPT\"}"}}]}}]}

`)
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}

`)
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"已放到卡片上。"}}]}

`)
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}

`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	dir, _ := settingsDir()
	cfg := `{"apiServer":"` + srv.URL + `","apiKey":"test-key","defaultModel":"mock-model","models":["mock-model"]}`
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "settings.json"), []byte(cfg), 0o644)

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	var results []StreamEvent
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "tool_result" {
			results = append(results, ev)
		}
	}

	a.runAgent(StreamRequest{Prompt: "做个 PPT", ConvId: "test-conv", RequestId: "req-sf", Model: "mock-model"},
		Settings{APIServer: srv.URL, APIKey: "test-key", DefaultModel: "mock-model",
			Models: []string{"mock-model"}, PermissionMode: "auto"},
		srv.URL, "test-key", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	var got *StreamEvent
	for i := range results {
		if results[i].Tool == "show_files" {
			got = &results[i]
		}
	}
	if got == nil {
		t.Fatal("未收到 show_files 的 tool_result 事件")
	}
	if got.Error != "" {
		t.Fatalf("show_files 执行失败: %s", got.Error)
	}
	if len(got.Attachments) != 1 {
		t.Fatalf("tool_result 应带 1 个附件, got %d", len(got.Attachments))
	}
	att := got.Attachments[0]
	if att.Name != "deck.pptx" || att.Path != deck {
		t.Fatalf("附件路径不对: %+v", att)
	}
	if att.Intro != "给你的 PPT" {
		t.Fatalf("附件 intro 丢失: %q", att.Intro)
	}
	if att.External {
		t.Fatal("工作区内文件不应标记 External")
	}
	if !strings.Contains(got.Result, "deck.pptx") {
		t.Fatalf("工具结果文本应提到文件: %q", got.Result)
	}
}
