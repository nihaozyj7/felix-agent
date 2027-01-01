package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type engineeringHost struct {
	verificationHost
	t              *testing.T
	ws             string
	executed, asks []string
}

func (*engineeringHost) CurrentModel(string) string { return "writer" }
func (*engineeringHost) ToolSchemas(disabled map[string]bool, model string, _ bool) []map[string]any {
	var tools []map[string]any
	for _, name := range []string{"write", "shell", "mcp__qa__check", "hidden"} {
		if !disabled[name] {
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": name, "description": model}})
		}
	}
	return tools
}
func (*engineeringHost) FindTool(name string) (*Tool, bool) {
	return &Tool{Name: name, ReadOnly: name == "mcp__qa__check"}, true
}
func (*engineeringHost) OutsideWriteTarget(name string, _ json.RawMessage, _ string) string {
	if name == "write" {
		return "outside"
	}
	return ""
}
func (h *engineeringHost) AskTool(_ context.Context, ev StreamEvent, name, _ string) bool {
	if !strings.HasPrefix(ev.CallId, "loop-tool-r-") {
		h.t.Errorf("审批 ID: %s", ev.CallId)
	}
	h.asks = append(h.asks, name)
	return name != "write"
}
func (h *engineeringHost) ExecuteTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if Workspace(ctx) != h.ws || RequestId(ctx) != "r" || ConvId(ctx) != "c" || Model(ctx) != "judge" || HostFrom(ctx) != h || !strings.HasPrefix(CallId(ctx), "loop-tool-r-") {
		h.t.Error("验收工具上下文错误")
	}
	h.executed = append(h.executed, name)
	if strings.Contains(string(args), "fail") {
		return "", fmt.Errorf("2 errors")
	}
	return "checked", nil
}

func TestEngineeringReviewLoop(t *testing.T) {
	h := &engineeringHost{t: t, ws: t.TempDir()}
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		n := step.Add(1)
		var in struct {
			Model string
			Tools []map[string]any
		}
		if json.Unmarshal(body, &in) != nil || len(in.Tools) != 3 || (n == 2) != (in.Model == "writer") {
			t.Errorf("模型或工具不符: %d %+v", n, in)
		}
		delta := map[string]any{}
		finish := "stop"
		switch n {
		case 1:
			delta["content"] = `["实证：检查结果"]`
		case 2:
			delta["content"] = "candidate"
		case 3:
			finish = "tool_calls"
			delta["content"] = "private progress"
			var calls []map[string]any
			for i, name := range []string{"hidden", "unadvertised", "write", "shell", "shell", "shell"} {
				args := []string{`{}`, `{}`, `{}`, `{"command":"git push"}`, `{"command":"fail"}`, `{"command":"test"}`}[i]
				calls = append(calls, map[string]any{"index": i, "id": fmt.Sprint("t", i), "type": "function", "function": map[string]string{"name": name, "arguments": args}})
			}
			delta["tool_calls"] = calls
		case 4, 5, 6, 7, 8, 9, 10, 11, 12:
			if n == 4 && (!strings.Contains(string(body), "V2: checked") || strings.Contains(string(body), "V1:") || !strings.Contains(string(body), "用户拒绝") || !strings.Contains(string(body), "尚未放行")) {
				t.Errorf("验收工具反馈: %s", body)
			}
			finish = "tool_calls"
			delta["tool_calls"] = []any{map[string]any{"index": 0, "id": fmt.Sprint("m", n), "type": "function", "function": map[string]string{"name": "mcp__qa__check", "arguments": fmt.Sprintf(`{"case":%d}`, n)}}}
		case 13:
			delta["content"] = `[{"id":1,"status":"PASS","source":"V11","detail":"verified"}]`
		default:
			t.Errorf("意外的请求 %d", n)
			delta["content"] = "[]"
		}
		b, _ := json.Marshal(delta)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":%s,\"finish_reason\":%q}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n", b, finish)
	}))
	defer srv.Close()
	cfg := Config{PermissionMode: "yolo", LoopModel: "judge", ShellName: "shell", DisabledTools: []string{"hidden"}, ToolPermissions: map[string]string{"shell": "ask"}, CompressThreshold: 70, PromptFunc: func(key, _ string, _ map[string]any) string { return key }}
	NewEngine(h).Run(StreamRequest{LoopMode: true, ConvId: "c", RequestId: "r", Prompt: "check"}, cfg, h.ws, srv.URL, "key", "writer")
	last := h.events[len(h.events)-1]
	if last.Kind != "done" || last.Content != "candidate" || last.Usage.PromptTokens != 130 || len(h.executed) != 11 || strings.Join(h.asks, ",") != "write,shell,shell" {
		t.Fatalf("%+v executed=%v asked=%v", last, h.executed, h.asks)
	}
	var results, usage int
	for _, ev := range h.events {
		if ev.Kind == "tool_result" && strings.HasPrefix(ev.CallId, "loop-tool-") {
			results++
		}
		if ev.Kind == "usage" && ev.Tool == "loop_verify" {
			usage++
		}
		if ev.Kind == "text_delta" && ev.Delta != "candidate" {
			t.Fatalf("验收正文泄漏: %+v", ev)
		}
	}
	if results != 15 || usage != 12 {
		t.Fatalf("工具事件 %d，用量事件 %d", results, usage)
	}
}

func TestReviewModelAndBudget(t *testing.T) {
	v := verification{cfg: Config{LoopModel: "judge", LoopOutput: 512, VisionModels: []string{"writer"}}, tokens: 140}
	v.selectModel("writer", 32000, 2048)
	if v.model != "judge" || v.req.MaxContextTokens != 0 || v.req.MaxOutputTokens != 512 {
		t.Fatal("没有独立选择验收模型和预算")
	}
	v.criteria = []string{"视觉：运行效果"}
	v.selectModel("writer", 32000, 2048)
	if !v.visual || !v.fallback || v.model != "writer" || v.req.MaxContextTokens != 32000 {
		t.Fatal("未按生成的视觉项回退")
	}
	h := &verificationHost{}
	r := reviewSession{Host: h, gate: &v, total: &Usage{}}
	if r.shouldStop() {
		t.Fatal("验收不应因 token 用量停止")
	}
	r.Emit(StreamEvent{Kind: "usage", Usage: &Usage{PromptTokens: 10}})
	if r.shouldStop() || r.err != nil || r.total.PromptTokens != 10 {
		t.Fatal("验收不应设置 token 预算上限")
	}
}
