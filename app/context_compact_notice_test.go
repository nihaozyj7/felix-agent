package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"felix/agent"
)

// TestCompactionSummaryTimeoutSane 摘要超时不能压得太短:历史实测的压缩耗时
// 30/38/65/31 秒,超时过短会把大部分压缩变成「摘要失败 → 旧历史直接丢弃」,
// 比多等几十秒更糟;同时要远小于无上限挂死。
func TestCompactionSummaryTimeoutSane(t *testing.T) {
	if compactionSummaryTimeout < 30*time.Second {
		t.Errorf("compactionSummaryTimeout = %v, 不应低于实测样本量级(30s)", compactionSummaryTimeout)
	}
	if compactionSummaryTimeout > 90*time.Second {
		t.Errorf("compactionSummaryTimeout = %v, 过长会让压缩阶段长时间无反馈", compactionSummaryTimeout)
	}
}

// TestCompactEmitsPreNoticeAndCapsSummaryCall 压缩调用摘要模型前先推一条可感知提示
// (压缩期间前端零事件,长时静默看起来像卡死),且摘要请求带输出上限与独立超时上下文。
func TestCompactEmitsPreNoticeAndCapsSummaryCall(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())

	var mu sync.Mutex
	var reqBody map[string]any
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls++
		_ = json.Unmarshal(body, &reqBody)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"旧对话摘要要点"}}]}`)
	}))
	defer srv.Close()

	app := &App{}
	var events []StreamEvent
	app.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, ev)
	}
	cfg := Settings{TitleModel: "summary-model"}
	messages := []map[string]any{
		{"role": "user", "content": strings.Repeat("a", 20000)}, // ≈6666 token
		{"role": "assistant", "content": "r1"},
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "r2"},
		{"role": "user", "content": "第三问"},
	}
	// 带上宿主上下文:compactMessages 经 HostFrom(ctx) 推事件(引擎内由 Run 注入)
	ctx := context.WithValue(context.Background(), agent.HostKey, app)

	removed, _, summary := app.compactMessages(ctx, "ct-notice", srv.URL, "k", cfg, &messages, 1000)
	if removed == 0 {
		t.Fatal("用例应触发整回合压缩")
	}
	if summary != "旧对话摘要要点" {
		t.Fatalf("摘要 = %q, want 旧对话摘要要点", summary)
	}

	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("摘要模型应调用 1 次, got %d", calls)
	}
	if n, _ := reqBody["max_tokens"].(float64); int(n) != compactionSummaryMaxTokens {
		t.Errorf("摘要请求 max_tokens = %#v, want %d", reqBody["max_tokens"], compactionSummaryMaxTokens)
	}
	if len(events) == 0 {
		t.Fatal("压缩前应推一条提示事件")
	}
	ev := events[0]
	if ev.Kind != "context_compacted" {
		t.Errorf("提示事件 kind = %q, want context_compacted(前端已处理的类型)", ev.Kind)
	}
	if !strings.Contains(ev.Content, "正在压缩") {
		t.Errorf("提示文案应说明正在压缩, got %q", ev.Content)
	}
	// 只是提示:不能带覆盖条数,否则前端会误回写已压缩进度
	if ev.CoveredCount != 0 || ev.Summary != "" {
		t.Errorf("提示事件不应带摘要/覆盖条数: summary=%q covered=%d", ev.Summary, ev.CoveredCount)
	}
}
