package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// TestCompactModelLLMDisablesThinking 压缩调用必须按模型家族下发关思考参数:
// 思考 token 对「整理已有历史」无贡献,却实测让单次耗时/输出翻倍。
func TestCompactModelLLMDisablesThinking(t *testing.T) {
	cases := []struct {
		model string
		key   string
		want  any
	}{
		{model: "deepseek-flash", key: "thinking", want: map[string]any{"type": "disabled"}},
		{model: "gpt-6-luna", key: "reasoning_effort", want: "none"},
	}
	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&got)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
			}))
			defer srv.Close()
			llm := &compactModelLLM{baseURL: srv.URL, apiKey: "k", model: tc.model}
			resp, err := llm.Chat(context.Background(), "sys",
				[]map[string]any{{"role": "user", "content": "hi"}}, nil, 0)
			if err != nil {
				t.Fatalf("Chat: %v", err)
			}
			if !reflect.DeepEqual(got[tc.key], tc.want) {
				b, _ := json.Marshal(got)
				t.Errorf("请求体 %s 应为 %v,实际请求体 %s", tc.key, tc.want, b)
			}
			if content, _ := resp.Message["content"].(string); content != "ok" {
				t.Errorf("响应 content = %q", content)
			}
		})
	}
}
