package main

/* R14 端到端:单回合长工具循环中途遇到上游「上下文超限」时,不再直接把本次推理
 * 作废。压缩删不掉旧回合(整段对话只有一个回合)时退回强制 microcompact,把旧工具
 * 结果正文占位化后重试同一轮;连工具结果都没得清时给出明确根因。 */

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"felix/agent"
	"felix/ctxlog"
)

// singleTurnHistory 构造单用户回合的长工具循环历史(前端「继续」时物化出的形态)。
func singleTurnHistory(rounds int, toolBody string) []ChatMsg {
	history := []ChatMsg{{Role: "user", Content: "修复物理引擎的接触滑动问题"}}
	for i := 0; i < rounds; i++ {
		id := fmt.Sprintf("call_%d", i)
		tc := agent.ToolCall{ID: id, Type: "function"}
		tc.Function.Name = "read"
		tc.Function.Arguments = `{"path":"physics.go"}`
		history = append(history,
			ChatMsg{Role: "assistant", Content: "", ToolCalls: []agent.ToolCall{tc}},
			ChatMsg{Role: "tool", Content: toolBody, ToolCallID: id},
		)
	}
	return history
}

// newOverflowMock 模拟:首个主流式请求 400 超窗 → 压缩摘要请求(stream:false)→
// 重试成功。返回服务、主流式请求体记录、主流式请求次数。
func newOverflowMock(t *testing.T) (*httptest.Server, func() (calls int, bodies []string)) {
	t.Helper()
	var mu sync.Mutex
	var calls int
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf, _ := io.ReadAll(r.Body)
		body := string(buf)
		// 摘要压缩请求是非流式 JSON;直接回摘要,不计入主流式请求
		if strings.Contains(body, `"stream":false`) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"content":"压缩摘要:已修复大部分接触问题"}}]}`)
			return
		}
		mu.Lock()
		calls++
		n := calls
		bodies = append(bodies, body)
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"This model's maximum context length is 8192 tokens","type":"invalid_request_error"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"已恢复并完成"}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv, func() (int, []string) {
		mu.Lock()
		defer mu.Unlock()
		return calls, append([]string(nil), bodies...)
	}
}

// TestRunAgentOverflowRecoversSingleTurn 单回合长循环中途 400:强制压缩后重试成功,
// 且重试请求里的旧工具结果已被占位化。
func TestRunAgentOverflowRecoversSingleTurn(t *testing.T) {
	isolateAppData(t)
	srv, stats := newOverflowMock(t)

	a := newTestApp(t)
	col := newEvCollector()
	a.emitHook = col.hook()
	history := singleTurnHistory(24, strings.Repeat("tool-output-line\n", 176)) // ≈3000 字符/条
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runAgent(StreamRequest{
			Prompt: "", ConvId: "ct-overflow", RequestId: "req-overflow",
			History: history, Model: "mock-model", MaxContextTokens: 131072,
		}, Settings{APIServer: srv.URL, APIKey: "test-key", DefaultModel: "mock-model", Models: []string{"mock-model"}, PermissionMode: "auto"},
			srv.URL, "test-key", "mock-model")
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("超窗自救流程超时")
	}

	calls, bodies := stats()
	if calls != 2 {
		t.Fatalf("主流式请求次数 = %d, want 2(首次 400 + 压缩后重试)", calls)
	}
	retried := bodies[1]
	if !strings.Contains(retried, "旧工具结果已清理") {
		t.Error("重试请求里的旧工具结果应已被占位化")
	}
	if len(retried) >= len(bodies[0]) {
		t.Errorf("重试请求体未变小: %d → %d", len(bodies[0]), len(retried))
	}

	ev := col.waitKind("context_compacted", 2*time.Second)
	if ev == nil {
		t.Fatal("应推送强制压缩事件")
	}
	if !strings.Contains(ev.Content, "强制压缩") {
		t.Errorf("压缩事件文案应说明强制压缩, got %q", ev.Content)
	}
	if !col.waitEnded(2 * time.Second) {
		t.Fatal("未收到结束事件(重试应成功完成)")
	}
}

// TestRunAgentOverflowNoCompressible 已无可压缩内容时给出明确根因,
// 而不是笼统的「模型调用失败」。
func TestRunAgentOverflowNoCompressible(t *testing.T) {
	isolateAppData(t)
	logDir := t.TempDir()
	ctxlog.SetDir(logDir)
	defer ctxlog.SetDir("")
	srv, stats := newOverflowMock(t)

	a := newTestApp(t)
	col := newEvCollector()
	a.emitHook = col.hook()
	history := singleTurnHistory(24, "ok") // 结果都很短:既无旧回合可删,也无长结果可占位化
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runAgent(StreamRequest{
			Prompt: "", ConvId: "ct-overflow-nc", RequestId: "req-overflow-nc",
			History: history, Model: "mock-model", MaxContextTokens: 131072,
		}, Settings{APIServer: srv.URL, APIKey: "test-key", DefaultModel: "mock-model", Models: []string{"mock-model"}, PermissionMode: "auto"},
			srv.URL, "test-key", "mock-model")
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("超窗失败路径超时")
	}

	if calls, _ := stats(); calls != 1 {
		t.Fatalf("无可压缩内容时不应重试, 主流式请求次数 = %d", calls)
	}
	ev := col.waitKind("error", 2*time.Second)
	if ev == nil {
		t.Fatal("应推送 error 事件")
	}
	if !strings.Contains(ev.Error, "无可压缩内容") {
		t.Errorf("错误文案应给出根因, got %q", ev.Error)
	}
	if strings.Contains(ev.Error, "模型调用失败") {
		t.Errorf("不应退化为笼统的模型调用失败, got %q", ev.Error)
	}

	// 「超窗且无法自救」必须留下埋点(recovered=false),便于统计发生率
	ctxlog.Flush(2 * time.Second)
	entries, _ := os.ReadDir(logDir)
	var rec map[string]any
	for _, e := range entries {
		f, err := os.Open(filepath.Join(logDir, e.Name()))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			var r map[string]any
			if json.Unmarshal(sc.Bytes(), &r) == nil && r["kind"] == "overflow" {
				rec = r
			}
		}
		f.Close()
	}
	if rec == nil {
		t.Fatal("超窗失败应写入 overflow 埋点")
	}
	if recovered, _ := rec["recovered"].(bool); recovered {
		t.Errorf("无法自救时 recovered 应为 false, rec=%v", rec)
	}
}
