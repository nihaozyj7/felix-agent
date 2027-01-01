package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGuardCycles(t *testing.T) {
	for _, progress := range []bool{true, false} {
		var g loopGuard
		for i := 0; i < loopRepeatTimes*2; i++ {
			result := "unchanged"
			if progress {
				result = fmt.Sprint(i)
			}
			note := g.observe([]ToolCall{mkCall([]string{"read", "grep"}[i%2], "{}")}, []string{result})
			if (note != "") != (!progress && i == loopRepeatTimes*2-1) {
				t.Fatalf("progress=%v round=%d: %s", progress, i, note)
			}
		}
	}
}

type recoveryHost struct {
	visualHost
	executed atomic.Int32
}

func (*recoveryHost) Compact(context.Context, string, string, string, *[]map[string]any, int) (int, int, string) {
	return 0, 0, ""
}
func (h *recoveryHost) ExecuteTool(context.Context, string, json.RawMessage) (string, error) {
	h.executed.Add(1)
	return strings.Repeat("a", 3000), nil
}

func TestIndependentOverflows(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 2 || n == 4 {
			http.Error(w, "context_length_exceeded", 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 || n == 3 {
			fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t%d","type":"function","function":{"name":"view_image","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", n)
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	h := &recoveryHost{}
	NewEngine(h).Run(StreamRequest{Prompt: "question", RequestId: "r", ConvId: "c"}, Config{CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }}, t.TempDir(), server.URL, "key", "model")
	if calls.Load() != 5 || h.executed.Load() != 2 || h.events[len(h.events)-1].Kind != "done" {
		t.Fatalf("calls=%d tools=%d last=%+v", calls.Load(), h.executed.Load(), h.events[len(h.events)-1])
	}
}

func TestLiveBudgetReset(t *testing.T) {
	base := contextOverrides{32000, 8192, 50}
	input, output, pct := base.resolve("test", contextOverrides{64000, 4096, 80})
	if input != 64000 || output != 4096 || pct != 80 {
		t.Fatal(input, output, pct)
	}
	input, output, pct = base.resolve("test", contextOverrides{})
	if input != ResolveContextLimit("test") || output != 0 || pct != 70 {
		t.Fatal(input, output, pct)
	}
}

type switchBudgetHost struct{ recoveryHost }

func (h *switchBudgetHost) CurrentModel(string) string {
	if h.executed.Load() > 0 {
		return "second"
	}
	return "first"
}
func TestModelSwitchBudget(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string
			Max   int `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			if body.Model != "first" || body.Max != 4096 {
				t.Error(body)
			}
			fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"id","type":"function","function":{"name":"view_image","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":5000}}`+"\n\ndata: [DONE]\n\n")
			return
		}
		if body.Model != "second" || body.Max != 0 {
			t.Error(body)
		}
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	h := &switchBudgetHost{}
	NewEngine(h).Run(StreamRequest{Prompt: strings.Repeat("z", 10000), MaxContextTokens: 32000, MaxOutputTokens: 4096, RequestId: "r", ConvId: "c"}, Config{CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }}, t.TempDir(), server.URL, "key", "first")
	for _, ev := range h.events {
		if ev.Kind == "ctx_budget" && ev.Model == "second" {
			if ev.CtxLimit != ResolveContextLimit("second") || ev.CtxBudget != computeMsgBudget(ev.CtxLimit, ev.CtxFixed, resolveOutputReserve(0), 1) {
				t.Fatal(ev)
			}
			return
		}
	}
	t.Fatal("未切换至新模型")
}

// 即使宿主报告 removed>0,也不能重发同样大小的超限输入。
type stalledRecoveryHost struct{ recoveryHost }

func (*stalledRecoveryHost) Compact(context.Context, string, string, string, *[]map[string]any, int) (int, int, string) {
	return 1, 0, ""
}
func TestOverflowNoProgress(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "context_length_exceeded", 400)
	}))
	defer server.Close()
	h := &stalledRecoveryHost{}
	NewEngine(h).Run(StreamRequest{Prompt: "question", RequestId: "r", ConvId: "c"}, Config{CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }}, t.TempDir(), server.URL, "key", "model")
	if calls.Load() != 1 || h.events[len(h.events)-1].Kind != "error" {
		t.Fatal("未缩减的超限请求被重发")
	}
}

func TestPlainResumeGuidance(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []map[string]any }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		text := fmt.Sprint(body.Messages)
		if strings.Count(text, "guide-first") != 1 || strings.Count(text, "guide-second") != 1 || strings.Index(text, "guide-first") > strings.Index(text, "guide-second") {
			t.Error(text)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, okChat("ok"))
	}))
	defer server.Close()
	h := &verificationHost{}
	NewEngine(h).Run(StreamRequest{Prompt: "question", LoopGuides: []string{"guide-first", "guide-second"}, RequestId: "r", ConvId: "c"}, Config{CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }}, t.TempDir(), server.URL, "key", "model")
	if h.events[len(h.events)-1].Kind != "done" {
		t.Fatal("未完成恢复")
	}
}
