package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 回归:重试尝试的思考段 id 必须与失败尝试不同(与 text 段一致带 -r<attempt>)。
func TestStreamLLMRetryThinkSegID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"first think\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	var thinkSegs []string
	onThink := func(segId, delta string) { thinkSegs = append(thinkSegs, segId) }
	onThinkEnd := func(string) {}
	onText := func(string, string) {}
	onTool := func(int, string) {}
	resp, err := StreamLLM(context.Background(), srv.Client(), srv.URL, "k", "m", "", nil, nil, "", 0,
		0, 1, StreamIdleTime, onThink, onThinkEnd, onText, onTool, nil)
	if err != nil {
		t.Fatalf("StreamLLM: %v", err)
	}
	if resp == nil || len(thinkSegs) == 0 {
		t.Fatalf("未收到思考段回调: %v", thinkSegs)
	}
	for _, id := range thinkSegs {
		if id != "think-0-1-r1" {
			t.Fatalf("重试尝试的思考段 id = %q, want think-0-1-r1", id)
		}
	}
}

// 回归:只读预取不能越过同轮中排在前面的非只读调用(如 write/shell)。
func TestPrefetchStopsAtNonReadOnly(t *testing.T) {
	h := &prefetchHost{
		tools: map[string]*Tool{"read": readTool("read"), "write": {Name: "write"}},
		exec:  func(ctx context.Context, name string, args json.RawMessage) (string, error) { return name, nil },
	}
	// write 开头的轮次:后面的 read 不能被预取(否则会抢在 write 之前执行)
	got := prefetchReadOnly(h, context.Background(), "c", "r", 0, makeCalls("write", "read", "read"), Config{PermissionMode: "auto"}, nil, 0)
	if len(got) != 0 {
		t.Fatalf("write 之后的 read 不应被预取, got %d", len(got))
	}
	// read, write, read:只预取队首连续的那 1 个 read
	calls := makeCalls("read", "write", "read")
	got2 := prefetchReadOnly(h, context.Background(), "c", "r", 0, calls, Config{PermissionMode: "auto"}, nil, 0)
	if len(got2) != 1 {
		t.Fatalf("应只预取队首 1 个 read, got %d", len(got2))
	}
	ch, ok := got2[calls[0].ID]
	if !ok {
		t.Fatal("队首 read 应被预取")
	}
	if pr := <-ch; pr.err != nil || pr.result != "read" {
		t.Fatalf("预取结果异常: %+v", pr)
	}
}

// 回归:Stop 早于请求注册时必须留下闩锁,等 runWith 注册时立即取消。
func TestEngineStopLatchesBeforeRun(t *testing.T) {
	e := NewEngine(nil)
	e.Stop("req-late")
	e.mu.Lock()
	latched := e.stopped["req-late"]
	e.mu.Unlock()
	if !latched {
		t.Fatal("Stop 应在请求尚未注册时记录闩锁")
	}
}
