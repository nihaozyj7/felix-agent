package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// compactImageHost 在 visualHost(工具附图)基础上接管 Compact:第一次压缩把序列
// 重建成 [摘要块, 确认, 末尾保留的附图消息],让附图消息的下标从一个位置漂到另一个
// (模拟真实压缩插入摘要块、整块删旧回合后的重建)。
type compactImageHost struct {
	visualHost
	compactCalls atomic.Int32
}

func (h *compactImageHost) Compact(_ context.Context, _, _, _ string, messages *[]map[string]any, _ int) (int, int, string) {
	if h.compactCalls.Add(1) > 1 {
		return 0, 0, ""
	}
	old := *messages
	next := []map[string]any{SummaryBlock("旧对话摘要"), SummaryAckMessage()}
	next = append(next, old[len(old)-1:]...) // 只留最后一条:工具附图消息
	*messages = next
	return len(old) - 1, 1, "旧对话摘要"
}

func (h *compactImageHost) ExecuteTool(ctx context.Context, name string, _ json.RawMessage) (string, error) {
	if name != "view_image" {
		return "ok", nil
	}
	if !AttachImage(ctx, VisionImage{Name: "result.png", DataURI: "data:image/png;base64,QUJD"}) {
		return "", fmt.Errorf("未收集图片")
	}
	return "result.png", nil
}

// TestPendingVisionSurvivesCompaction B04:压缩重建 messages 后,待降级的工具附图
// 消息不能失去跟踪 —— 本轮调用成功后必须把它降级为占位,否则图片 base64 会永久
// 留在上下文里(此后每一轮请求都带着它)。三段都要成立:
//   - 压缩发生的本轮:模型仍能看到图(附图存活),下标漂移不影响降级;
//   - 本轮调用成功后:原地降级为占位;
//   - 下一轮请求:不再带 base64。
func TestPendingVisionSurvivesCompaction(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t1","type":"function","function":{"name":"view_image","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
		case 2:
			fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t2","type":"function","function":{"name":"noop","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
		default:
			fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		}
	}))
	defer server.Close()

	h := &compactImageHost{}
	NewEngine(h).Run(StreamRequest{Prompt: "q", RequestId: "r", ConvId: "c", MaxContextTokens: 300},
		Config{CompressThreshold: 70, PromptFunc: func(string, string, map[string]any) string { return "system" }},
		t.TempDir(), server.URL, "key", "model")

	mu.Lock()
	got := append([]string(nil), bodies...)
	mu.Unlock()
	if n := calls.Load(); n != 3 {
		t.Fatalf("模型调用次数 = %d, want 3", n)
	}
	if n := h.compactCalls.Load(); n != 1 {
		t.Fatalf("压缩调用次数 = %d, want 1", n)
	}
	last := h.events[len(h.events)-1]
	if last.Kind != "done" {
		t.Fatalf("终态 = %s %s", last.Kind, last.Error)
	}
	// 压缩发生的这一轮:附图仍随请求发给模型(模型这轮还没看过它)
	if !strings.Contains(got[1], "data:image/png;base64,QUJD") {
		t.Fatal("压缩所在轮的请求应仍带附图")
	}
	// 调用成功后附图被原地降级,下一轮请求不再带 base64
	if strings.Contains(got[2], "data:image/png;base64,") {
		t.Fatal("调用成功后的下一轮请求仍带着图片 base64:压缩后待降级附图失去跟踪")
	}
	if !strings.Contains(got[2], "图片已查看") {
		t.Fatal("下一轮请求应包含降级占位文案")
	}
}
