package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// 截断样例正文:长度超过 AI 判断阈值,以冒号收尾(典型异常中断)。
const truncatedReply = "现在读取物理引擎完整代码，定位接触物体缓慢滑动很久的根源，先从碰撞检测模块开始分析："

// isJudgeRequest 判断请求是否为异常结束判断(非流式)调用。
func isJudgeRequest(body string) bool {
	return strings.Contains(body, `"stream":false`)
}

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

// 集成:第一轮流被截断(无 [DONE]、无 finish_reason),引擎应自动续跑;
// 第二轮正常收尾,done 内容包含两段正文,并发出 auto_continue 事件。
func TestRunAgentAutoContinueOnTruncatedStream(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	round := 0
	var secondBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(strings.Builder)
		_, _ = io.Copy(buf, r.Body)
		body := buf.String()
		w.Header().Set("Content-Type", "text/event-stream")
		if isJudgeRequest(body) { // 判断调用不应发生(硬性截断即可判定)
			t.Errorf("不应发起 AI 判断调用")
		}
		round++
		switch round {
		case 1:
			// 截断:不发 finish_reason 也不发 [DONE],连接直接结束
			writeStreamReply(w, truncatedReply, "", false)
		default:
			secondBody = body
			writeStreamReply(w, "已定位到根源并修复。", "stop", true)
		}
	}))
	defer srv.Close()

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	var doneEv *StreamEvent
	var autoContinueEv *StreamEvent
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "done" {
			d := ev
			doneEv = &d
		}
		if ev.Kind == "auto_continue" {
			e := ev
			autoContinueEv = &e
		}
	}

	a.runAgent(StreamRequest{Prompt: "修物理引擎", ConvId: "test-conv", RequestId: "req-1"},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}, AutoContinue: true},
		srv.URL, "k", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	if doneEv == nil {
		t.Fatal("未收到 done 事件")
	}
	if autoContinueEv == nil {
		t.Error("未收到 auto_continue 事件")
	}
	if !strings.Contains(doneEv.Content, truncatedReply) || !strings.Contains(doneEv.Content, "已定位到根源并修复") {
		t.Errorf("done.Content 应包含续跑前后两段正文, got: %q", doneEv.Content)
	}
	if secondBody == "" {
		t.Fatal("未收到续跑请求")
	}
	var req struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(secondBody), &req); err != nil {
		t.Fatalf("解析续跑请求失败: %v", err)
	}
	hasAssistant, hasResume := false, false
	for _, m := range req.Messages {
		if m["role"] == "assistant" && strings.Contains(fmt.Sprint(m["content"]), truncatedReply) {
			hasAssistant = true
		}
		if m["role"] == "user" && strings.Contains(fmt.Sprint(m["content"]), "疑似被中断") {
			hasResume = true
		}
	}
	if !hasAssistant || !hasResume {
		t.Errorf("续跑请求应包含截断正文(assistant)与继续指令(user), assistant=%v resume=%v", hasAssistant, hasResume)
	}
}

// 集成:流正常收尾但回复话没说完,通过 AI 判断(abnormal=true)触发续跑。
func TestRunAgentAutoContinueViaJudge(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	streamRounds := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(strings.Builder)
		_, _ = io.Copy(buf, r.Body)
		body := buf.String()
		if isJudgeRequest(body) {
			// 判断调用:返回 abnormal=true
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"abnormal\": true, \"reason\": \"以冒号结尾\"}"}}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		streamRounds++
		if streamRounds == 1 {
			writeStreamReply(w, truncatedReply, "stop", true)
			return
		}
		writeStreamReply(w, "继续:已读取完毕并完成修复。", "stop", true)
	}))
	defer srv.Close()

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	var doneEv *StreamEvent
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "done" {
			d := ev
			doneEv = &d
		}
	}

	a.runAgent(StreamRequest{Prompt: "修物理引擎", ConvId: "test-conv", RequestId: "req-1"},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}, AutoContinue: true},
		srv.URL, "k", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	if doneEv == nil {
		t.Fatal("未收到 done 事件")
	}
	if streamRounds != 2 {
		t.Errorf("流式调用应共 2 轮(首次 + 续跑), got %d", streamRounds)
	}
	if !strings.Contains(doneEv.Content, "已读取完毕并完成修复") {
		t.Errorf("done.Content 缺少续跑内容, got: %q", doneEv.Content)
	}
}

// 集成:AI 判断始终返回 abnormal,续跑达到上限后强制结束,不无限循环。
func TestRunAgentAutoContinueCap(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	streamRounds := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(strings.Builder)
		_, _ = io.Copy(buf, r.Body)
		body := buf.String()
		if isJudgeRequest(body) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"abnormal\": true, \"reason\": \"测试\"}"}}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		streamRounds++
		writeStreamReply(w, truncatedReply, "stop", true)
	}))
	defer srv.Close()

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	doneReceived := false
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "done" {
			doneReceived = true
		}
	}

	a.runAgent(StreamRequest{Prompt: "修物理引擎", ConvId: "test-conv", RequestId: "req-1"},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}, AutoContinue: true},
		srv.URL, "k", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	if !doneReceived {
		t.Fatal("达到续跑上限后未发出 done")
	}
	// 1 次初始 + autoContinueMax(3) 次续跑 = 4 轮流式调用
	if streamRounds > 4 {
		t.Errorf("续跑次数超限: 流式调用共 %d 轮", streamRounds)
	}
}

// 集成:AutoContinue 关闭时不做判断、不续跑,首轮即正常结束。
func TestRunAgentAutoContinueDisabled(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	judgeCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(strings.Builder)
		_, _ = io.Copy(buf, r.Body)
		body := buf.String()
		if isJudgeRequest(body) {
			judgeCalled = true
		}
		w.Header().Set("Content-Type", "text/event-stream")
		// 截断流(无 [DONE]):开启时应续跑,关闭时应直接结束
		writeStreamReply(w, truncatedReply, "", false)
	}))
	defer srv.Close()

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	doneReceived := false
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "done" {
			doneReceived = true
		}
	}

	a.runAgent(StreamRequest{Prompt: "修物理引擎", ConvId: "test-conv", RequestId: "req-1"},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}, AutoContinue: false},
		srv.URL, "k", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	if !doneReceived {
		t.Fatal("开关关闭时应正常结束")
	}
	if judgeCalled {
		t.Error("开关关闭时不应发起 AI 判断调用")
	}
}
