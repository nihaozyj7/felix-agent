package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestJudgeAbnormalEndTimeout 判定调用必须在独立短超时内返回:
// 收尾关键路径上的判定不能拖到分钟级(回归:原先 60s 超时,最坏情况 done 前多等一分钟)。
func TestJudgeAbnormalEndTimeout(t *testing.T) {
	old := judgeTimeout
	judgeTimeout = 50 * time.Millisecond
	defer func() { judgeTimeout = old }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond) // 模拟慢判定
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"abnormal\":false}"}}]}`)
	}))
	defer srv.Close()

	start := time.Now()
	_, _, err := JudgeAbnormalEnd(context.Background(), srv.Client(), srv.URL, "k", "m", "一段回复:", "")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("判定请求超过独立短超时后应返回错误(由调用方 fail-open)")
	}
	if elapsed > 250*time.Millisecond {
		t.Fatalf("判定超时未生效: 耗时 %v, judgeTimeout=50ms", elapsed)
	}
}

// TestJudgeRequestParams 判定请求体:关闭已收录思考家族的思考、限制输出长度。
func TestJudgeRequestParams(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"abnormal\": true, \"reason\": \"以冒号结尾\"}"}}]}`)
	}))
	defer srv.Close()

	abnormal, reason, err := JudgeAbnormalEnd(context.Background(), srv.Client(), srv.URL, "k", "gpt-5-mini", "现在读取代码定位根源:", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !abnormal || reason != "以冒号结尾" {
		t.Fatalf("解析结果 = (%v, %q)", abnormal, reason)
	}
	if v, _ := got["stream"].(bool); v {
		t.Error("判定请求应为非流式")
	}
	if n, ok := got["max_tokens"].(float64); !ok || int(n) != judgeMaxOutputTokens {
		t.Errorf("max_tokens = %#v, want %d", got["max_tokens"], judgeMaxOutputTokens)
	}
	// gpt-5 家族:关闭思考 = reasoning_effort:none
	if v, _ := got["reasoning_effort"].(string); v != "none" {
		t.Errorf("reasoning_effort = %#v, want none(已收录思考家族应关闭思考)", got["reasoning_effort"])
	}
}

// TestJudgeUnknownModelNoThinkingParam 未收录思考规则的模型不注入思考参数(避免 400)。
func TestJudgeUnknownModelNoThinkingParam(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"abnormal\":false}"}}]}`)
	}))
	defer srv.Close()

	if _, _, err := JudgeAbnormalEnd(context.Background(), srv.Client(), srv.URL, "k", "unknown-model", "一段完整回复。", ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, has := got["reasoning_effort"]; has {
		t.Errorf("未收录模型不应注入 reasoning_effort, body=%v", got)
	}
	if _, has := got["thinking"]; has {
		t.Errorf("未收录模型不应注入 thinking, body=%v", got)
	}
}
