package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// 集成:工具调用循环进行中切换模型 → 下一次模型请求即使用新模型,
// 并且预算口径(ctx_budget 的窗口)随之切到新模型的窗口,不再沿用旧模型。
func TestRunAgentSwitchModelMidLoop(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	const oldModel = "mock-model"
	const newModel = "switched-model"

	app := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{},
		loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}

	var mu sync.Mutex
	var bodies []string
	var switchedEv *StreamEvent
	var budgetLimits []int
	app.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		switch ev.Kind {
		case "model_switched":
			e := ev
			switchedEv = &e
		case "ctx_budget":
			budgetLimits = append(budgetLimits, ev.CtxLimit)
		}
	}

	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		buf := new(strings.Builder)
		_, _ = io.Copy(buf, r.Body)
		mu.Lock()
		bodies = append(bodies, buf.String())
		it := len(bodies)
		mu.Unlock()

		if it == 1 {
			// 第一轮:让模型发起一次只读工具调用(ls)。
			round++
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ls","arguments":""}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\".\"}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			// 模拟用户在工具执行期间切换模型(前端 SetConversationModel)。
			app.SetConversationModel("test-conv", newModel)
			return
		}
		// 第二轮:本轮已按新模型发起,正常收尾。
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"完成","reasoning_content":""}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	dir, _ := settingsDir()
	cfg := `{"apiServer":"` + srv.URL + `","apiKey":"test-key","defaultModel":"` + oldModel + `","models":["` + oldModel + `","` + newModel + `"]}`
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(dir+"\\settings.json", []byte(cfg), 0o644)

	// 旧的请求模型配了 380k 窗口:切到没有单独配置的新模型后,窗口必须回落到默认值,
	// 否则新模型会被 380k 的预算撑爆。
	settings := Settings{APIServer: srv.URL, APIKey: "test-key", DefaultModel: oldModel,
		Models: []string{oldModel, newModel}, PermissionMode: "auto",
		ModelContexts: map[string]ModelContext{oldModel: {Input: 380000, Output: 128000}}}

	app.runAgent(StreamRequest{Prompt: "看下目录", ConvId: "test-conv", RequestId: "req-switch",
		Model: oldModel, MaxContextTokens: 380000, MaxOutputTokens: 128000}, settings, srv.URL, "test-key", oldModel)

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("应有 2 次模型请求,实际 %d 次", len(bodies))
	}
	if !strings.Contains(bodies[0], `"model":"`+oldModel+`"`) {
		t.Errorf("第 1 次请求应使用旧模型, body=%s", bodies[0][:min(len(bodies[0]), 400)])
	}
	if !strings.Contains(bodies[1], `"model":"`+newModel+`"`) {
		t.Errorf("第 2 次请求应使用切换后的新模型, body=%s", bodies[1][:min(len(bodies[1]), 400)])
	}
	if switchedEv == nil {
		t.Fatal("应发出 model_switched 事件,让用户看到切换已生效")
	}
	if switchedEv.Model != newModel {
		t.Errorf("model_switched.Model = %q, 期望 %q", switchedEv.Model, newModel)
	}
	// 第二轮 ctx_budget 应使用默认窗口(新模型没有单独配置窗口)。
	if len(budgetLimits) < 2 {
		t.Fatalf("应有 2 次 ctx_budget 事件,实际 %v", budgetLimits)
	}
	if budgetLimits[0] != 380000 {
		t.Errorf("第 1 轮窗口应为请求值 380000, got %d", budgetLimits[0])
	}
	if budgetLimits[1] != 131072 {
		t.Errorf("切换后窗口应回落到默认 131072, got %d", budgetLimits[1])
	}
}

// 集成:运行中切到「内置窗口表已收录、但设置里没有单独配置」的模型时,
// 预算必须按内置表切到新模型自己的窗口(R23:Go 侧也要有窗口表,
// 否则 1M 窗口的模型会被按 128K 提前压缩)。
func TestRunAgentSwitchModelUsesBuiltinWindow(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	const oldModel = "mock-model"
	const newModel = "gpt-5-mini" // 内置表:400000

	app := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{},
		loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}

	var mu sync.Mutex
	var budgetLimits []int
	app.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "ctx_budget" {
			budgetLimits = append(budgetLimits, ev.CtxLimit)
		}
	}

	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		mu.Lock()
		round++
		it := round
		mu.Unlock()
		if it == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ls","arguments":""}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\".\"}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			app.SetConversationModel("test-conv", newModel) // 工具执行期间切换
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"完成"}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	settings := Settings{APIServer: srv.URL, APIKey: "test-key", DefaultModel: oldModel,
		Models: []string{oldModel, newModel}, PermissionMode: "auto"}

	app.runAgent(StreamRequest{Prompt: "看下目录", ConvId: "test-conv", RequestId: "req-switch",
		Model: oldModel, MaxContextTokens: 131072}, settings, srv.URL, "test-key", oldModel)

	mu.Lock()
	defer mu.Unlock()
	if len(budgetLimits) < 2 {
		t.Fatalf("应有 2 次 ctx_budget 事件,实际 %v", budgetLimits)
	}
	if budgetLimits[0] != 131072 {
		t.Errorf("第 1 轮窗口应为请求值 131072, got %d", budgetLimits[0])
	}
	if budgetLimits[1] != 400000 {
		t.Errorf("切到内置表收录的 gpt-5-mini 后窗口应为 400000, got %d", budgetLimits[1])
	}
}

// SetConversationModel / CurrentModel 按对话隔离:一个对话切换不影响其他对话。
func TestConversationModelIsolatedByConv(t *testing.T) {
	a := &App{}
	a.SetConversationModel("conv-a", "model-x")
	if got := a.CurrentModel("conv-a"); got != "model-x" {
		t.Errorf("conv-a 应为 model-x, got %q", got)
	}
	if got := a.CurrentModel("conv-b"); got != "" {
		t.Errorf("conv-b 未切换过应为空串, got %q", got)
	}
	// 空模型名 = 恢复默认:清掉记录
	a.SetConversationModel("conv-a", "")
	if got := a.CurrentModel("conv-a"); got != "" {
		t.Errorf("清空后应为空串, got %q", got)
	}
}

// 保存设置时清掉「已从模型列表里删除」的对话模型记录:用户删掉 A 后在同一对话
// 改用 B 继续,工具循环不得再切回已删除的 A。
func TestConvModelPrunedWhenModelRemoved(t *testing.T) {
	oldAppData := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", oldAppData)

	a := &App{}
	base := Settings{APIServer: "http://127.0.0.1:1/v1", APIKey: "test-key",
		Models: []string{"model-a", "model-b"}, DefaultModel: "model-a"}
	if err := a.SaveConfig(base); err != nil {
		t.Fatalf("首次保存设置失败: %v", err)
	}
	a.SetConversationModel("conv-a", "model-a")
	a.SetConversationModel("conv-b", "model-b")

	next := base
	next.Models = []string{"model-b"}
	next.DefaultModel = "model-b"
	if err := a.SaveConfig(next); err != nil {
		t.Fatalf("二次保存设置失败: %v", err)
	}
	if got := a.CurrentModel("conv-a"); got != "" {
		t.Errorf("已删除的 model-a 记录应被清理, got %q", got)
	}
	if got := a.CurrentModel("conv-b"); got != "model-b" {
		t.Errorf("仍在列表里的 model-b 记录应保留, got %q", got)
	}
	// 清理只针对已删除的模型:同一对话重新切换仍然生效
	a.SetConversationModel("conv-a", "model-b")
	if got := a.CurrentModel("conv-a"); got != "model-b" {
		t.Errorf("重新切换后应为 model-b, got %q", got)
	}
}
