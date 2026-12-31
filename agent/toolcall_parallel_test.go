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
	"time"

	"felix/ctxlog"
)

/* ================= B02 / B12 回归 =================
 *
 * B02 上游不下发 tool_calls[].id 或同轮复用同一个 id 时:
 *   - 该 id 要作为 assistant.tool_calls[].id 与 tool.tool_call_id 成对回填给模型,
 *     还会被微压缩等按 id 配对的地方引用;
 *   - 并发预取曾按模型给的 id 索引结果通道,重复 id 会让两个调用串结果
 *     (先到的那份结果被覆盖,后一个从已关闭通道读到零值)。
 * 现在 StreamLLM 结束时补齐/去重 id,预取改用调用下标作键。
 *
 * B12 预取 goroutine 把工具自身耗时写进 prefetchResult.ms,主循环曾只取
 * result/err,把「读 channel 的残余等待」当工具执行耗时记进埋点。
 */

// TestNormalizeToolCallIDs 补齐/去重规则:首个合法 id 原样保留,空与重复的
// 合成唯一 id,合成时不能占用同一响应里后面才出现的合法 id。
func TestNormalizeToolCallIDs(t *testing.T) {
	cases := []struct {
		name string
		ids  []string
	}{
		{"全部合法且唯一", []string{"call_a", "call_b", "call_c"}},
		{"全部为空", []string{"", ""}},
		{"同轮重复", []string{"dup", "dup", "dup"}},
		{"空与重复混合", []string{"", "dup", "", "dup", "ok"}},
	}
	for _, c := range cases {
		calls := make([]ToolCall, len(c.ids))
		for i, id := range c.ids {
			calls[i].ID = id
			calls[i].Function.Name = "read"
		}
		normalizeToolCallIDs(calls, 3)
		seen := make(map[string]bool, len(calls))
		for i, tc := range calls {
			if tc.ID == "" {
				t.Fatalf("%s: 第 %d 个调用的 id 仍为空", c.name, i)
			}
			if seen[tc.ID] {
				t.Fatalf("%s: 第 %d 个调用 id 重复 %q", c.name, i, tc.ID)
			}
			seen[tc.ID] = true
		}
		// 合法且首次出现的 id 不能被改动(正常上游的 id 原样透传)
		first := map[string]bool{}
		for i, id := range c.ids {
			if id != "" && !first[id] && calls[i].ID != id {
				t.Fatalf("%s: 首个合法 id %q 被改成了 %q", c.name, id, calls[i].ID)
			}
			if id != "" {
				first[id] = true
			}
		}
	}

	// 合成的 id 不能撞上同响应里靠后的合法 id:先到的空 id 不能抢走后面那个真 id
	c0 := mkCall("read", "{}")
	c1 := mkCall("read", "{}")
	c1.ID = "call_0_1_1"
	calls := []ToolCall{c0, c1}
	normalizeToolCallIDs(calls, 0)
	if calls[0].ID == "" || calls[0].ID == calls[1].ID || calls[1].ID != "call_0_1_1" {
		t.Fatalf("合成 id 占用了靠后的合法 id: %q %q", calls[0].ID, calls[1].ID)
	}
}

// TestStreamLLMNormalizesToolCallIDs 上游不给 / 重复给 id 时,StreamLLM 产出的
// ToolCalls 必须带非空且唯一的 id;全合法时原样保留(不动正常上游)。
func TestStreamLLMNormalizesToolCallIDs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"dup","type":"function","function":{"name":"read","arguments":"{}"}}]}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"dup","type":"function","function":{"name":"read","arguments":"{}"}}]}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":2,"type":"function","function":{"name":"ls","arguments":"{}"}}]}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	resp, err := StreamLLM(context.Background(), srv.Client(), srv.URL, "k", "m", "", nil, nil, "", 0, 4, 0, StreamIdleTime, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("StreamLLM: %v", err)
	}
	if len(resp.ToolCalls) != 3 {
		t.Fatalf("tool_calls 数 = %d, want 3", len(resp.ToolCalls))
	}
	if resp.ToolCalls[0].ID != "dup" {
		t.Errorf("首个合法 id 应原样保留, got %q", resp.ToolCalls[0].ID)
	}
	seen := map[string]bool{"dup": true}
	for i, tc := range resp.ToolCalls[1:] {
		if tc.ID == "" || seen[tc.ID] {
			t.Fatalf("第 %d 个调用的 id 未规范化: %q(已见 %v)", i+1, tc.ID, seen)
		}
		seen[tc.ID] = true
	}
	if resp.ToolCalls[1].Function.Name != "read" || resp.ToolCalls[2].Function.Name != "ls" {
		t.Errorf("规范化不应改动调用顺序/名字: %+v", resp.ToolCalls)
	}
}

// loopToolHost 跑完整工具循环的最小宿主:工具按参数返回结果,可注入单次执行耗时。
// 只实现循环实际会调到的方法,其余沿用内嵌 nil 接口(本用例不会走到)。
type loopToolHost struct {
	Host
	events    []StreamEvent
	execDelay time.Duration
	executed  atomic.Int32
}

func (h *loopToolHost) Emit(ev StreamEvent) { h.events = append(h.events, ev) }
func (h *loopToolHost) AskTool(context.Context, StreamEvent, string, string) bool {
	return false
}
func (h *loopToolHost) AskLoop(context.Context, StreamRequest, string) bool { return true }
func (h *loopToolHost) ToolSchemas(map[string]bool, string, bool) []map[string]any {
	return nil
}
func (h *loopToolHost) FindTool(name string) (*Tool, bool) { return readTool(name), true }
func (h *loopToolHost) ExecuteTool(ctx context.Context, _ string, args json.RawMessage) (string, error) {
	h.executed.Add(1)
	if h.execDelay > 0 {
		time.Sleep(h.execDelay)
	}
	return "out:" + string(args), nil
}
func (h *loopToolHost) Compact(context.Context, string, string, string, *[]map[string]any, int) (int, int, string) {
	return 0, 0, ""
}
func (h *loopToolHost) FeedResult(_ context.Context, _ string, _ string, _ json.RawMessage, result string, _ error) (string, string) {
	return result, ""
}
func (h *loopToolHost) SystemContext(string) string                               { return "" }
func (h *loopToolHost) HTTPClient() *http.Client                                  { return http.DefaultClient }
func (h *loopToolHost) ToolAskConfirmed(string) bool                              { return false }
func (h *loopToolHost) OutsideWriteTarget(string, json.RawMessage, string) string { return "" }
func (h *loopToolHost) ToolLabel(name string) string                              { return name }
func (h *loopToolHost) ContextOverrides(string) (int, int, float64)               { return 0, 0, 0 }
func (h *loopToolHost) CurrentModel(string) string                                { return "" }

// toolLoopServer 前两轮:先下发一轮工具调用(可定制),再回 "done"。
func toolLoopServer(t *testing.T, firstDelta string, bodies *[][]byte) *httptest.Server {
	t.Helper()
	var calls atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*bodies = append(*bodies, body)
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":%s,\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n", firstDelta)
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
}

// TestLoopToolCallIDNoMixUp 端到端:同一轮两个 read 复用了同一个 id、第三个没有 id,
// 三个调用必须各自拿到自己的结果(不串),回填给模型的 tool_call_id 互不相同,
// 且每个 tool 消息与对应 assistant.tool_calls[].id 严格成对。
func TestLoopToolCallIDNoMixUp(t *testing.T) {
	var bodies [][]byte
	delta := `{"tool_calls":[` +
		`{"index":0,"id":"dup","type":"function","function":{"name":"read","arguments":"{\"path\":\"a\"}"}},` +
		`{"index":1,"id":"dup","type":"function","function":{"name":"read","arguments":"{\"path\":\"b\"}"}},` +
		`{"index":2,"type":"function","function":{"name":"read","arguments":"{\"path\":\"c\"}"}}]}`
	srv := toolLoopServer(t, delta, &bodies)
	defer srv.Close()

	h := &loopToolHost{}
	NewEngine(h).Run(StreamRequest{Prompt: "q", RequestId: "r", ConvId: "c"},
		Config{PermissionMode: "auto", CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }},
		t.TempDir(), srv.URL, "k", "m")

	if last := h.events[len(h.events)-1]; last.Kind != "done" {
		t.Fatalf("终态应为 done, got %+v", last)
	}
	if len(bodies) != 2 {
		t.Fatalf("应只有 2 次模型请求, got %d", len(bodies))
	}
	// 第一次请求里模型看到的三个工具调用
	var payload struct {
		Messages []struct {
			Role       string `json:"role"`
			ToolCallID string `json:"tool_call_id"`
			Content    any    `json:"content"`
			ToolCalls  []struct {
				ID       string `json:"id"`
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	var callIDs []string
	type toolMsg struct{ id, content string }
	var results []toolMsg
	if err := json.Unmarshal(bodies[1], &payload); err != nil {
		t.Fatalf("解析第二次请求失败: %v", err)
	}
	for _, m := range payload.Messages {
		switch m.Role {
		case "assistant":
			for _, tc := range m.ToolCalls {
				callIDs = append(callIDs, tc.ID)
			}
		case "tool":
			s, _ := m.Content.(string)
			results = append(results, toolMsg{m.ToolCallID, s})
		}
	}
	if len(callIDs) != 3 {
		t.Fatalf("assistant.tool_calls 数 = %d, want 3", len(callIDs))
	}
	seen := map[string]bool{}
	for _, id := range callIDs {
		if id == "" || seen[id] {
			t.Fatalf("回填给模型的 tool_calls id 为空或重复: %v", callIDs)
		}
		seen[id] = true
	}
	if len(results) != 3 {
		t.Fatalf("tool 消息数 = %d, want 3", len(results))
	}
	wantArgs := []string{`{"path":"a"}`, `{"path":"b"}`, `{"path":"c"}`}
	for i, r := range results {
		if r.id != callIDs[i] {
			t.Errorf("第 %d 条 tool 消息的 tool_call_id=%q 与调用 id=%q 不成对", i, r.id, callIDs[i])
		}
		if !strings.Contains(r.content, `"path":"`+string(rune('a'+i))+`"`) {
			t.Errorf("第 %d 个调用拿到别人的结果: %q", i, r.content)
		}
		if want := "out:" + wantArgs[i]; r.content != want {
			t.Errorf("第 %d 个调用结果 = %q, want %q", i, r.content, want)
		}
	}
}

// TestLoopPrefetchToolMs 预取轮次的耗时埋点必须是工具自身的实测耗时:
// 每个 tool_call.execMs ≈ 单次工具耗时(而不是主循环读 channel 的残余等待),
// round_end.toolMs = 各工具实测之和。修复前只有第一个调用拿到近似值,
// 后面的读等待近似 0,「一轮跑很久」会被错误归因到模型头上。
func TestLoopPrefetchToolMs(t *testing.T) {
	const per = 60 * time.Millisecond
	dir := t.TempDir()
	ctxlog.SetDir(dir)
	defer ctxlog.SetDir("")

	var bodies [][]byte
	delta := `{"tool_calls":[` +
		`{"index":0,"id":"t0","type":"function","function":{"name":"read","arguments":"{\"path\":\"a\"}"}},` +
		`{"index":1,"id":"t1","type":"function","function":{"name":"grep","arguments":"{\"pattern\":\"b\"}"}},` +
		`{"index":2,"id":"t2","type":"function","function":{"name":"ls","arguments":"{\"path\":\"c\"}"}}]}`
	srv := toolLoopServer(t, delta, &bodies)
	defer srv.Close()

	h := &loopToolHost{execDelay: per}
	NewEngine(h).Run(StreamRequest{Prompt: "q", RequestId: "r", ConvId: "c-ms"},
		Config{PermissionMode: "auto", CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }},
		t.TempDir(), srv.URL, "k", "m")
	if h.executed.Load() != 3 {
		t.Fatalf("3 个只读调用都应执行, got %d", h.executed.Load())
	}
	ctxlog.Flush(2 * time.Second)
	recs := readCtxLog(t, dir)
	var toolCalls, roundEnds int
	var roundToolMs float64
	for _, r := range recs {
		if r["conv"] != "c-ms" {
			continue
		}
		switch r["kind"] {
		case "tool_call":
			toolCalls++
			if ms := numOf(r["execMs"]); ms < float64(per.Milliseconds()-10) {
				t.Errorf("tool_call %v 的 execMs=%v 未反映工具实测耗时(应 ≥ %d)", r["tool"], ms, per.Milliseconds())
			}
		case "round_end":
			roundEnds++
			roundToolMs = numOf(r["toolMs"])
		}
	}
	if toolCalls != 3 || roundEnds != 1 {
		t.Fatalf("埋点条数不符: tool_call=%d round_end=%d", toolCalls, roundEnds)
	}
	if want := float64(3 * (per.Milliseconds() - 10)); roundToolMs < want {
		t.Errorf("round_end.toolMs=%v, 应接近三个工具实测之和(≥ %v)", roundToolMs, want)
	}
}

func numOf(v any) float64 {
	f, _ := v.(float64)
	return f
}
