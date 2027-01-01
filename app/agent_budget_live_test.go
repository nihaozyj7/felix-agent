package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// 集成:运行中调整「输入上下文」后,后续轮次的压缩判定口径立即跟随新值(历史 bug:
// ctxLimit 是请求开始时的快照,长工具循环期间用户调大窗口后仍按旧阈值线反复压缩,
// 状态栏刻度也停在旧触发点上)。
func TestRunAgentContextOverrideLive(t *testing.T) {
	// 隔离 APPDATA(工作区/设置)
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	dir, _ := settingsDir()
	_ = os.MkdirAll(dir, 0o755)
	settingsPath := filepath.Join(dir, "settings.json")

	var mu sync.Mutex
	round := 0
	var writeSettings func(input int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		mu.Lock()
		round++
		n := round
		mu.Unlock()
		if n == 1 {
			// 第一轮进行中:用户把「输入上下文」从 128k 调到 256k(模拟运行中调整设置)
			writeSettings(256000)
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ls","arguments":"{\"path\":\".\"}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"完成"}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	writeSettings = func(input int) {
		cfg := fmt.Sprintf(`{"apiServer":"%[1]s","apiKey":"test-key","defaultModel":"mock-model","models":["mock-model"],"modelContexts":{"mock-model":{"input":%[2]d,"output":0}}}`, srv.URL, input)
		_ = os.WriteFile(settingsPath, []byte(cfg), 0o644)
	}
	writeSettings(128000)

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var events []StreamEvent
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, ev)
	}

	a.runAgent(StreamRequest{Prompt: "看下目录", ConvId: "test-conv", RequestId: "req-1", Model: "mock-model", MaxContextTokens: 128000},
		Settings{APIServer: srv.URL, APIKey: "test-key", DefaultModel: "mock-model", Models: []string{"mock-model"},
			PermissionMode: "auto", CompressThreshold: 70},
		srv.URL, "test-key", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	var budgets []StreamEvent
	for _, ev := range events {
		if ev.Kind == "ctx_budget" {
			budgets = append(budgets, ev)
		}
	}
	if len(budgets) != 2 {
		t.Fatalf("ctx_budget 事件数 = %d, 期望 2(两轮各一)", len(budgets))
	}
	// 第一轮沿用请求解析值 128k;第二轮跟随运行中调整后的 256k。触发点恒为窗口 × 70%。
	if budgets[0].CtxLimit != 128000 || budgets[0].CtxTrigger != 128000*70/100 {
		t.Errorf("第 1 轮口径 = %d / 触发点 %d, 期望 128000 / 89600", budgets[0].CtxLimit, budgets[0].CtxTrigger)
	}
	if budgets[1].CtxLimit != 256000 || budgets[1].CtxTrigger != 256000*70/100 {
		t.Errorf("第 2 轮口径 = %d / 触发点 %d, 期望 256000 / 179200(每轮重读设置,不再用请求快照)",
			budgets[1].CtxLimit, budgets[1].CtxTrigger)
	}
}
