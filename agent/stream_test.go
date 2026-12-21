package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// noopStreamCBs 返回一组空回调,供 StreamLLM 测试使用。
func noopStreamCBs() (func(string, string), func(string), func(string, string), func(int, string)) {
	return func(string, string) {}, func(string) {}, func(string, string) {}, func(int, string) {}
}

// TestStreamLLMToolCallArgsAccumulate 校验流式 tool_calls 按调用下标累积参数:
// 单个调用的大参数被拆成多片,多个调用交错到达时 args 仍按各自 index 拼接完整,
// 且 onToolStart 每个 index 只触发一次。这是 R4 的直接回归(改用 strings.Builder 累积)。
func TestStreamLLMToolCallArgsAccumulate(t *testing.T) {
	// 参数正文分 400 片到达(旧实现每片复制已累积整串,平方级)
	big := strings.Repeat("x", 4000)
	const chunk = 10
	var sse strings.Builder
	writeDelta := func(fragment string) { sse.WriteString("data: " + fragment + "\n\n") }
	// 第一个调用:先 id/name,再分片追加参数
	writeDelta(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"write","arguments":""}}]}}]}`)
	for i := 0; i < len(big); i += chunk {
		end := i + chunk
		if end > len(big) {
			end = len(big)
		}
		writeDelta(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"` + big[i:end] + `"}}]}}]}`)
	}
	// 第二个调用与第一个交错:index 1(服务端可能并行吐多个调用)
	writeDelta(`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"ls","arguments":"{\"p"}}]}}]}`)
	writeDelta(`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"ath\":\".\"}"}}]}}]}`)
	writeDelta(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
	writeDelta(`[DONE]`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, sse.String())
	}))
	defer srv.Close()

	var mu sync.Mutex
	started := map[int]string{}
	onThink, onThinkEnd, onText := func(string, string) {}, func(string) {}, func(string, string) {}
	onTool := func(index int, name string) {
		mu.Lock()
		defer mu.Unlock()
		if _, dup := started[index]; dup {
			t.Errorf("index %d 的 onToolStart 触发了多次", index)
		}
		started[index] = name
	}
	resp, err := StreamLLM(context.Background(), srv.Client(), srv.URL, "k", "m", "", nil, nil, "", 0, 0, 0,
		StreamIdleTime, onThink, onThinkEnd, onText, onTool, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.ToolCalls) != 2 {
		t.Fatalf("tool_calls 数 = %d, want 2", len(resp.ToolCalls))
	}
	// 按 index 升序还原:第 1 条是 index 0 的 write,参数按分片顺序完整拼接
	if resp.ToolCalls[0].ID != "call_a" || resp.ToolCalls[0].Function.Name != "write" {
		t.Errorf("第 1 个调用元信息错: %+v", resp.ToolCalls[0])
	}
	if got := resp.ToolCalls[0].Function.Arguments; got != big {
		t.Errorf("参数累积不完整: got len=%d want len=%d", len(got), len(big))
	}
	if resp.ToolCalls[1].Function.Arguments != `{"path":"."}` {
		t.Errorf("第 2 个调用参数 = %q, want %q", resp.ToolCalls[1].Function.Arguments, `{"path":"."}`)
	}
	mu.Lock()
	defer mu.Unlock()
	if started[0] != "write" || started[1] != "ls" {
		t.Errorf("onToolStart 记录 = %v, want map[0:write 1:ls]", started)
	}
}

// 服务端不发 [DONE] 直接断开时 StreamDone=false、FinishReason 保留最后收到的值。
func TestStreamLLMIntegrityFlags(t *testing.T) {
	cases := []struct {
		name       string
		sse        string
		wantDone   bool
		wantFinish string
	}{
		{"正常收尾", "data: {\"choices\":[{\"delta\":{\"content\":\"你好\"},\"finish_reason\":null}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", true, "stop"},
		{"长度截断", "data: {\"choices\":[{\"delta\":{\"content\":\"截断\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n", true, "length"},
		{"无 DONE 断开", "data: {\"choices\":[{\"delta\":{\"content\":\"话说一半\"}}]}\n\n", false, ""},
		{"无 DONE 但带 finish_reason", "data: {\"choices\":[{\"delta\":{\"content\":\"x\"},\"finish_reason\":\"tool_calls\"}]}\n\n", false, "tool_calls"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, c.sse)
			}))
			defer srv.Close()
			onThink, onThinkEnd, onText, onTool := noopStreamCBs()
			resp, err := StreamLLM(context.Background(), srv.Client(), srv.URL, "k", "m", "", nil, nil, "", 0, 0, 0,
				StreamIdleTime, onThink, onThinkEnd, onText, onTool, nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if resp.StreamDone != c.wantDone {
				t.Fatalf("StreamDone = %v, want %v", resp.StreamDone, c.wantDone)
			}
			if resp.FinishReason != c.wantFinish {
				t.Fatalf("FinishReason = %q, want %q", resp.FinishReason, c.wantFinish)
			}
		})
	}
}
func TestIdleDespiteHeartbeat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 60; i++ {
			fmt.Fprint(w, ": ping\n\ndata: {\"choices\":[{\"delta\":{}}]}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}))
	defer srv.Close()
	a, b, c, d := noopStreamCBs()
	_, err := StreamLLM(context.Background(), srv.Client(), srv.URL, "k", "m", "", nil, nil, "", 0, 0, 0, 120*time.Millisecond, a, b, c, d, nil)
	if err == nil || !strings.Contains(err.Error(), "空闲超时") {
		t.Fatalf("err=%v", err)
	}
}
