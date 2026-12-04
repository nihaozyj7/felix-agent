package main

import (
	"bufio"
	"context"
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

// compactionTestMessages 构造「一个可整块压缩的旧回合 + 最近两个回合」。
func compactionTestMessages() []map[string]any {
	return []map[string]any{
		{"role": "user", "content": strings.Repeat("a", 20000)}, // ≈6666 token
		{"role": "assistant", "content": "r1"},
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "r2"},
		{"role": "user", "content": "第三问"},
	}
}

// newSummaryServer 返回记录请求模型、固定返回指定摘要的 mock 摘要服务。
func newSummaryServer(t *testing.T, summary string) (*httptest.Server, func() (model string, calls int)) {
	t.Helper()
	var mu sync.Mutex
	var model string
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		model = req.Model
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, summary)
	}))
	t.Cleanup(srv.Close)
	return srv, func() (string, int) {
		mu.Lock()
		defer mu.Unlock()
		return model, calls
	}
}

// TestCompactionSummaryFallsBackToCurrentModel R15:没配标题/摘要模型时,
// 摘要退回当前对话模型(经 ctx 注入),不再退化成「静默丢弃旧历史」。
func TestCompactionSummaryFallsBackToCurrentModel(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	srv, stats := newSummaryServer(t, "当前模型生成的摘要")
	app := &App{}

	ctx := context.WithValue(context.Background(), agent.ModelKey, "current-model")
	messages := compactionTestMessages()
	removed, _, summary := app.compactMessages(ctx, "ct-fallback", srv.URL, "k", Settings{}, &messages, 1000)
	if removed == 0 {
		t.Fatal("用例应触发整回合压缩")
	}
	if summary != "当前模型生成的摘要" {
		t.Fatalf("摘要 = %q, want 当前模型生成的摘要", summary)
	}
	if model, calls := stats(); model != "current-model" || calls != 1 {
		t.Errorf("摘要请求 model=%q calls=%d, want current-model/1", model, calls)
	}
}

// TestCompactionSummaryPrefersCurrentModel 摘要默认跟随当前对话模型:标题模型常用于
// 短文本(起标题/小摘要),拿它压长对话会把代码与结论细节压掉。
func TestCompactionSummaryPrefersCurrentModel(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	srv, stats := newSummaryServer(t, "当前模型生成的摘要")
	app := &App{}

	ctx := context.WithValue(context.Background(), agent.ModelKey, "current-model")
	messages := compactionTestMessages()
	if _, _, summary := app.compactMessages(ctx, "ct-title", srv.URL, "k", Settings{TitleModel: "title-model"}, &messages, 1000); summary != "当前模型生成的摘要" {
		t.Fatalf("摘要 = %q, want 当前模型生成的摘要", summary)
	}
	if model, _ := stats(); model != "current-model" {
		t.Errorf("摘要请求 model = %q, want current-model(当前对话模型优先)", model)
	}
}

// TestCompactionSummaryFallsBackToTitleModel 拿不到当前模型时用标题模型兜底。
func TestCompactionSummaryFallsBackToTitleModel(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	srv, stats := newSummaryServer(t, "标题模型摘要")
	app := &App{}

	messages := compactionTestMessages()
	if _, _, summary := app.compactMessages(context.Background(), "ct-fallback-title", srv.URL, "k", Settings{TitleModel: "title-model"}, &messages, 1000); summary != "标题模型摘要" {
		t.Fatalf("摘要 = %q, want 标题模型摘要", summary)
	}
	if model, _ := stats(); model != "title-model" {
		t.Errorf("摘要请求 model = %q, want title-model", model)
	}
}

// TestCompactWithoutModelLogsHint 完全拿不到摘要模型时,必须留下明确原因埋点:
// 「摘要为空」不能看起来像无来由的失败。
func TestCompactWithoutModelLogsHint(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	logDir := t.TempDir()
	ctxlog.SetDir(logDir)
	defer ctxlog.SetDir("")

	app := &App{}
	messages := compactionTestMessages()
	// baseURL 为空、ctx 无模型、Settings 未配标题模型:不可能生成摘要
	removed, covered, summary := app.compactMessages(context.Background(), "ct-nomodel", "", "", Settings{}, &messages, 1000)
	if removed == 0 || covered == 0 {
		t.Fatalf("用例应触发压缩: removed=%d covered=%d", removed, covered)
	}
	if summary != "" {
		t.Fatalf("无模型时不应有摘要, got %q", summary)
	}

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
			if json.Unmarshal(sc.Bytes(), &r) == nil && r["kind"] == "compact_summary" {
				rec = r
			}
		}
		f.Close()
	}
	if rec == nil {
		t.Fatal("无可用摘要模型时应写入 compact_summary 埋点")
	}
	if ok, _ := rec["ok"].(bool); ok {
		t.Errorf("ok 应为 false, rec=%v", rec)
	}
	if hint, _ := rec["hint"].(string); !strings.Contains(hint, "未配置摘要模型") {
		t.Errorf("hint 应说明未配置摘要模型, got %q", hint)
	}
}
