package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"felix/agent"
)

// fakeSummaryServer 返回固定摘要内容的假 LLM 服务(summary 为返回正文)。
func fakeSummaryServer(t *testing.T, summary string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		resp := map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": summary}},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
}

func blocks(text string) []map[string]any {
	return []map[string]any{{"role": "user", "content": text}}
}

// TestMergeCompactionSummaryAppends 旧摘要应原样保留,新摘要追加在尾部。
func TestMergeCompactionSummaryAppends(t *testing.T) {
	srv := fakeSummaryServer(t, "新一段摘要")
	defer srv.Close()
	app := &App{}
	got := app.mergeCompactionSummary(context.Background(), srv.URL, "k", "m", "旧摘要内容", blocks("对话"))
	if !strings.HasPrefix(got, "旧摘要内容") {
		t.Fatalf("旧摘要应原样保留在前, got %q", got)
	}
	if !strings.Contains(got, compactionAppendHeader) || !strings.Contains(got, "新一段摘要") {
		t.Fatalf("缺少追加段, got %q", got)
	}
}

// TestMergeCompactionSummaryEmptyOld 无旧摘要时直接返回新摘要(不加标题)。
func TestMergeCompactionSummaryEmptyOld(t *testing.T) {
	srv := fakeSummaryServer(t, "首段摘要")
	defer srv.Close()
	app := &App{}
	if got := app.mergeCompactionSummary(context.Background(), srv.URL, "k", "m", "", blocks("对话")); got != "首段摘要" {
		t.Fatalf("got %q, want 首段摘要", got)
	}
}

// TestMergeCompactionSummaryKeepsOldOnFailure 摘要生成失败时旧摘要原样保留。
func TestMergeCompactionSummaryKeepsOldOnFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	app := &App{}
	if got := app.mergeCompactionSummary(context.Background(), srv.URL, "k", "m", "旧摘要内容", blocks("对话")); got != "旧摘要内容" {
		t.Fatalf("失败时应保留旧摘要, got %q", got)
	}
}

// TestMergeCompactionSummaryRollup 超过上限时整体重写(不再保留分段)。
func TestMergeCompactionSummaryRollup(t *testing.T) {
	srv := fakeSummaryServer(t, "合并后的短摘要")
	defer srv.Close()
	app := &App{}
	long := strings.Repeat("旧", summaryRollupChars+10)
	got := app.mergeCompactionSummary(context.Background(), srv.URL, "k", "m", long, blocks("对话"))
	if got != "合并后的短摘要" {
		t.Fatalf("超长应整体重写, got %q", got)
	}
}

// countingSummaryServer 记录被调用次数(ok=false 时一律返回 500)。
func countingSummaryServer(t *testing.T, summary string, ok bool) (*httptest.Server, func() int) {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		if !ok {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": summary}}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv, func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
}

// TestMergeCompactionSummaryLongOldSingleCall 旧摘要已接近上限时只调一次模型:
// 回归「先摘要新块、再重写合并」两次串行调用(实测最坏压缩 65s 的一半花在第二次)。
func TestMergeCompactionSummaryLongOldSingleCall(t *testing.T) {
	srv, calls := countingSummaryServer(t, "合并后的短摘要", true)
	app := &App{}
	long := strings.Repeat("旧", summaryRollupChars)
	got := app.mergeCompactionSummary(context.Background(), srv.URL, "k", "m", long, blocks("对话"))
	if got != "合并后的短摘要" {
		t.Fatalf("got %q, want 合并后的短摘要", got)
	}
	if n := calls(); n != 1 {
		t.Errorf("模型调用次数 = %d, want 1(超限时应一次生成合并摘要)", n)
	}
}

// TestMergeCompactionSummaryRewriteFailsKeepsOld 一次性重写失败时保留旧摘要,
// 且不在失败路径上补发调用(失败再等一轮只会把静默时间翻倍)。
func TestMergeCompactionSummaryRewriteFailsKeepsOld(t *testing.T) {
	srv, calls := countingSummaryServer(t, "", false)
	app := &App{}
	long := strings.Repeat("旧", summaryRollupChars)
	if got := app.mergeCompactionSummary(context.Background(), srv.URL, "k", "m", long, blocks("对话")); got != long {
		t.Fatalf("重写失败应保留旧摘要, got %d 字", len([]rune(got)))
	}
	if n := calls(); n != 1 {
		t.Errorf("模型调用次数 = %d, want 1(失败不补发)", n)
	}
}

// TestCompactStopAt 压缩停止线必须等于压缩目标(compactTargetRatio 生效)。
// 回归:早期实现会被「阈值线 × 95%」顶高,导致压完贴着触发线、一两轮后再次
// 触发,一次压缩变成连压两次(每次全量 cache miss)。
func TestCompactStopAt(t *testing.T) {
	cases := []struct {
		name   string
		th     int
		target int
	}{
		{"无阈值线", 0, 600},
		{"阈值线更高也不上抬", 1000, 600},
		{"阈值线更低", 500, 600},
	}
	for _, c := range cases {
		ctx := context.Background()
		if c.th > 0 {
			ctx = agent.WithCompactThreshold(ctx, c.th)
		}
		if got := compactStopAt(ctx, c.target); got != c.target {
			t.Errorf("%s: compactStopAt = %d, want %d(停止线必须等于目标)", c.name, got, c.target)
		}
	}
}

// TestCompactReusesOldSummary 压缩时旧摘要保留 + 新段追加(不被整体重写)。
func TestCompactReusesOldSummary(t *testing.T) {
	old := t.TempDir()
	t.Setenv("APPDATA", old)
	srv := fakeSummaryServer(t, "第二段摘要")
	defer srv.Close()

	app := &App{}
	cfg := Settings{TitleModel: "m"}
	summaryMsg := map[string]any{"role": "user", "content": agent.SummaryMsgPrefix + "\n第一段摘要"}
	messages := []map[string]any{
		summaryMsg,
		{"role": "user", "content": strings.Repeat("a", 8000)},
		{"role": "assistant", "content": "r1"},
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "r2"},
		{"role": "user", "content": "第三问"},
	}
	_, _, summary := app.compactMessages(context.Background(), "ct-merge", srv.URL, "k", cfg, &messages, 1000)
	if !strings.HasPrefix(summary, "第一段摘要") {
		t.Fatalf("旧摘要应保留在原位, got %q", summary)
	}
	if !strings.Contains(summary, "第二段摘要") {
		t.Fatalf("缺少新段摘要, got %q", summary)
	}
}
