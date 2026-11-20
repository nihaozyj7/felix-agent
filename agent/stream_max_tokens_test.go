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

// TestStreamLLMMaxOutput 校验输出上限注入:
// 只有用户在「模型列表 → 输出上限」显式设置(>0)时才带 max_tokens,
// 未设置(0)时请求体里不应出现该字段(保持由模型自行决定输出长度)。
func TestStreamLLMMaxOutput(t *testing.T) {
	cases := []struct {
		name      string
		maxOutput int
		wantSent  bool
	}{
		{name: "未设置不注入", maxOutput: 0, wantSent: false},
		{name: "设置了上限注入 max_tokens", maxOutput: 8192, wantSent: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(body, &got)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer srv.Close()
			onThink, onThinkEnd, onText, onTool := noopStreamCBs()
			if _, err := StreamLLM(context.Background(), srv.Client(), srv.URL, "k", "m", "", nil, nil, "", 0, 1, c.maxOutput, 0, 0,
				StreamIdleTime, onThink, onThinkEnd, onText, onTool); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			v, ok := got["max_tokens"]
			if !c.wantSent {
				if ok {
					t.Fatalf("未设置输出上限却注入了 max_tokens: %#v", v)
				}
				return
			}
			n, ok := v.(float64)
			if !ok || int(n) != c.maxOutput {
				t.Fatalf("max_tokens = %#v, 期望 %d", v, c.maxOutput)
			}
		})
	}
}
