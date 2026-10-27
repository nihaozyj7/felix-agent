package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// 集成:上游连接在「只有思考、没有正文」时莫名断开(网关侧常见:上游 TLS 中断,
// 网关写完就关连接,felix 侧 scanner 无错、没有 [DONE] 也没有 finish_reason),
// 应把这一轮当作传输层失败自动重试,而不是拿前面累积的正文拼一个"正常结束"。
func TestRunAgentRetryOnTruncatedEmptyRound(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		round++
		if round == 1 {
			// 只有思考增量,随后直接断开:无正文、无 finish_reason、无 [DONE]
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"reasoning_content":"现在写 index.html,我要认真写。"}}]}`+"\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			return
		}
		// 重试成功:正常正文 + finish_reason + [DONE]
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"正文终于输出。"},"finish_reason":null}]}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	var doneEv *StreamEvent
	var errEv *StreamEvent
	var retryEv *StreamEvent
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		switch ev.Kind {
		case "done":
			d := ev
			doneEv = &d
		case "error":
			e := ev
			errEv = &e
		case "model_retry":
			r := ev
			retryEv = &r
		}
	}

	a.runAgent(StreamRequest{Prompt: "做个网页", ConvId: "test-conv", RequestId: "req-trunc"},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}, AutoContinue: true},
		srv.URL, "k", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	if errEv != nil {
		t.Fatalf("截断后应自动重试成功,不该报错, got: %s", errEv.Error)
	}
	if retryEv == nil {
		t.Error("未收到 model_retry 事件(用户应看到「正在重试」提示)")
	}
	if doneEv == nil {
		t.Fatal("未收到 done 事件")
	}
	if !strings.Contains(doneEv.Content, "正文终于输出") {
		t.Errorf("done.Content 应包含重试后的正文, got: %q", doneEv.Content)
	}
	if round < 2 {
		t.Errorf("应至少请求两次(首次截断 + 重试), got %d", round)
	}
}

// 集成:重试次数用尽仍是「空截断」时,应报错而不是静默假装成功。
func TestRunAgentTruncatedEmptyRoundExhausted(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		round++
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"reasoning_content":"思考中"}}]}`+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	defer srv.Close()

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	var doneEv *StreamEvent
	var errEv *StreamEvent
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		switch ev.Kind {
		case "done":
			d := ev
			doneEv = &d
		case "error":
			e := ev
			errEv = &e
		}
	}

	a.runAgent(StreamRequest{Prompt: "做个网页", ConvId: "test-conv", RequestId: "req-trunc2"},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}},
		srv.URL, "k", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	if doneEv != nil {
		t.Errorf("空截断且重试用尽时不该发 done(会被误当成正常结束), got content: %q", doneEv.Content)
	}
	if errEv == nil {
		t.Fatal("应上报错误事件")
	}
	if !strings.Contains(errEv.Error, "响应流提前断开") {
		t.Errorf("错误信息应说明是响应流提前断开, got: %q", errEv.Error)
	}
	// agent.modelRetryMax = 3(包内常量,root 测试不可见):共 1 次 + 3 次重试
	const retryMax = 3
	if round != retryMax+1 {
		t.Errorf("应重试 %d 次(共 %d 次请求), got %d", retryMax, retryMax+1, round)
	}
}

// 兼容:流没有 [DONE] 但给了 finish_reason(个别实现如此),不应被当成失败重试。
func TestRunAgentNoRetryWhenFinishReasonPresent(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		round++
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"你好。"},"finish_reason":null}]}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
	}))
	defer srv.Close()

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	var retryEv *StreamEvent
	var doneEv *StreamEvent
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		switch ev.Kind {
		case "model_retry":
			r := ev
			retryEv = &r
		case "done":
			d := ev
			doneEv = &d
		}
	}

	a.runAgent(StreamRequest{Prompt: "你好", ConvId: "test-conv", RequestId: "req-nofinish"},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}},
		srv.URL, "k", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	if retryEv != nil {
		t.Error("有 finish_reason 的正常收尾不该重试")
	}
	if round != 1 {
		t.Errorf("只应请求一次, got %d", round)
	}
	if doneEv == nil || !strings.Contains(doneEv.Content, "你好") {
		t.Errorf("应正常结束并包含正文, got %+v", doneEv)
	}
}
