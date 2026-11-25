package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// writeStreamReply 向 mock 服务器写一段流式回复。
func writeStreamReply(w http.ResponseWriter, content, finish string, done bool) {
	fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":%q}}]}`+"\n\n", content)
	if finish != "" {
		fmt.Fprintf(w, `data: {"choices":[{"delta":{},"finish_reason":%q}]}`+"\n\n", finish)
	}
	if done {
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
}

// 集成:前两次模型调用返回 500(模拟网络故障),第三次成功;
// 引擎应自动重试并最终正常结束,期间发出 model_retry 事件。
func TestRunAgentModelRetryOnServerError(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	// 缩短退避:测试中第一轮重试等待 1s,两次共 ~3s,可接受
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		calls++
		if calls <= 2 {
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, "upstream error")
			return
		}
		writeStreamReply(w, "重试后成功完成。", "stop", true)
	}))
	defer srv.Close()

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	var doneEv *StreamEvent
	var retryEvents []string
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "done" {
			d := ev
			doneEv = &d
		}
		if ev.Kind == "model_retry" {
			retryEvents = append(retryEvents, ev.Content)
		}
	}

	a.runAgent(StreamRequest{Prompt: "测试重试", ConvId: "test-conv", RequestId: "req-1"},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}},
		srv.URL, "k", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	if doneEv == nil {
		t.Fatal("重试成功后应发出 done 事件")
	}
	if !strings.Contains(doneEv.Content, "重试后成功完成") {
		t.Errorf("done.Content 缺少重试成功的回复, got: %q", doneEv.Content)
	}
	if len(retryEvents) != 2 {
		t.Errorf("应发出 2 次 model_retry 事件, got %d: %v", len(retryEvents), retryEvents)
	}
}

// 集成:持续失败达到重试上限后,仍发出 error 事件退出(不无限重试)。
func TestRunAgentModelRetryExhausted(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, "boom")
	}))
	defer srv.Close()

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	errReceived := false
	retryCount := 0
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "error" {
			errReceived = true
		}
		if ev.Kind == "model_retry" {
			retryCount++
		}
	}

	start := time.Now()
	a.runAgent(StreamRequest{Prompt: "测试重试", ConvId: "test-conv", RequestId: "req-1"},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}},
		srv.URL, "k", "mock-model")
	elapsed := time.Since(start)

	mu.Lock()
	defer mu.Unlock()
	if !errReceived {
		t.Fatal("重试耗尽后应发出 error 事件")
	}
	if retryCount > 3 {
		t.Errorf("重试次数超上限: %d", retryCount)
	}
	// 退避 1s+2s+4s = 7s,验证重试确实发生(而非首轮失败即退出)
	if elapsed < 3*time.Second {
		t.Errorf("重试退避未生效, 总耗时 %v", elapsed)
	}
}
