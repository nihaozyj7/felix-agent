package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 验证流式 usage 里的「缓存命中 / 未命中」输入 token 能从各家网关的不同字段
// 命名里解析出来(此前只认 DeepSeek 的 prompt_cache_hit/miss_tokens,
// OpenAI 风格的 prompt_tokens_details.cached_tokens 会被漏掉 → 命中率恒 0)。
func TestStreamLLMUsageCacheFields(t *testing.T) {
	cases := []struct {
		name     string
		usage    string
		wantHit  int
		wantMiss int
	}{
		{
			name:     "DeepSeek 命中未命中成对",
			usage:    `{"prompt_tokens":100,"completion_tokens":10,"prompt_cache_hit_tokens":80,"prompt_cache_miss_tokens":20}`,
			wantHit:  80,
			wantMiss: 20,
		},
		{
			name:     "短字段名 cache_hit/miss_tokens",
			usage:    `{"prompt_tokens":100,"completion_tokens":10,"cache_hit_tokens":64,"cache_miss_tokens":36}`,
			wantHit:  64,
			wantMiss: 36,
		},
		{
			name:     "OpenAI prompt_tokens_details.cached_tokens",
			usage:    `{"prompt_tokens":100,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":60}}`,
			wantHit:  60,
			wantMiss: 40,
		},
		{
			name:     "顶层 cached_tokens",
			usage:    `{"prompt_tokens":50,"completion_tokens":5,"cached_tokens":30}`,
			wantHit:  30,
			wantMiss: 20,
		},
		{
			name:     "Anthropic 风格 cache_read_input_tokens",
			usage:    `{"prompt_tokens":40,"completion_tokens":5,"cache_read_input_tokens":24}`,
			wantHit:  24,
			wantMiss: 16,
		},
		{
			name:     "网关 opencode 扩展块 opencode.tokens.cache_read",
			usage:    `{"prompt_tokens":7239,"completion_tokens":56,"prompt_tokens_details":{"cached_tokens":0},"opencode":{"tokens":{"input":199,"output":56,"cache_read":7040}}}`,
			wantHit:  7040,
			wantMiss: 199,
		},
		{
			name:     "无缓存字段时全部算未命中",
			usage:    `{"prompt_tokens":50,"completion_tokens":5}`,
			wantHit:  0,
			wantMiss: 50,
		},
		{
			name:     "只给命中数且命中超过输入数(异常数据不出现负数)",
			usage:    `{"prompt_tokens":10,"completion_tokens":5,"cached_tokens":30}`,
			wantHit:  30,
			wantMiss: 0,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sse := "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\n" +
				"data: {\"choices\":[],\"usage\":" + c.usage + "}\n\n" +
				"data: [DONE]\n\n"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, sse)
			}))
			defer srv.Close()
			onThink, onThinkEnd, onText, onTool := noopStreamCBs()
			resp, err := StreamLLM(context.Background(), srv.Client(), srv.URL, "k", "m", "", nil, nil, "", 0, 1, 0, 0, 0,
				StreamIdleTime, onThink, onThinkEnd, onText, onTool)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if resp.Usage.CacheHitTokens != c.wantHit || resp.Usage.CacheMissTokens != c.wantMiss {
				t.Fatalf("cache hit/miss = %d/%d, want %d/%d",
					resp.Usage.CacheHitTokens, resp.Usage.CacheMissTokens, c.wantHit, c.wantMiss)
			}
		})
	}
}

// 验证请求体显式索要 usage chunk(stream_options.include_usage),
// 这是流式下拿到输入/输出/缓存 token 的前提。
func TestStreamLLMRequestsUsageChunk(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	onThink, onThinkEnd, onText, onTool := noopStreamCBs()
	if _, err := StreamLLM(context.Background(), srv.Client(), srv.URL, "k", "m", "", nil, nil, "", 0, 1, 0, 0, 0,
		StreamIdleTime, onThink, onThinkEnd, onText, onTool); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	so, ok := got["stream_options"].(map[string]any)
	if !ok || so["include_usage"] != true {
		t.Fatalf("stream_options.include_usage 未随请求发送: %#v", got["stream_options"])
	}
}

// 验证网关不认 stream_options 时(400)自动去掉该字段重试一次:
// 对话本身不能因为用量统计字段而失败。
func TestStreamLLMStreamOptionsFallback(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		bodies = append(bodies, m)
		if _, has := m["stream_options"]; has {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"Unrecognized request argument supplied: stream_options"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	onThink, onThinkEnd, onText, onTool := noopStreamCBs()
	resp, err := StreamLLM(context.Background(), srv.Client(), srv.URL, "k", "m", "", nil, nil, "", 0, 1, 0, 0, 0,
		StreamIdleTime, onThink, onThinkEnd, onText, onTool)
	if err != nil {
		t.Fatalf("降级重试后仍失败: %v", err)
	}
	if resp.Content != "好" {
		t.Fatalf("Content = %q, want 好", resp.Content)
	}
	if len(bodies) != 2 {
		t.Fatalf("请求次数 = %d, want 2", len(bodies))
	}
	if _, has := bodies[1]["stream_options"]; has {
		t.Fatalf("重试请求仍带 stream_options")
	}
}

// 验证 400 但错误信息与 stream_options 无关时不重试(避免掩盖配置错误)。
func TestStreamLLMNoFallbackOnOtherBadRequest(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"model not found"}}`)
	}))
	defer srv.Close()
	onThink, onThinkEnd, onText, onTool := noopStreamCBs()
	if _, err := StreamLLM(context.Background(), srv.Client(), srv.URL, "k", "m", "", nil, nil, "", 0, 1, 0, 0, 0,
		StreamIdleTime, onThink, onThinkEnd, onText, onTool); err == nil {
		t.Fatal("期望返回错误")
	}
	if calls != 1 {
		t.Fatalf("请求次数 = %d, want 1", calls)
	}
}
