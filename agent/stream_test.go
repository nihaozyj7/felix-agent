package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// noopStreamCBs 返回一组空回调,供 StreamLLM 测试使用。
func noopStreamCBs() (func(string, string), func(string), func(string, string), func(int, string)) {
	return func(string, string) {}, func(string) {}, func(string, string) {}, func(int, string) {}
}

// 验证流完整性标记:正常收到 [DONE] 与 finish_reason=stop 时 StreamDone=true;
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
			resp, err := StreamLLM(context.Background(), srv.Client(), srv.URL, "k", "m", "", nil, nil, "", 0, 1, 0, 0, 0,
				StreamIdleTime, onThink, onThinkEnd, onText, onTool)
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
