package main

// 引导注入(对话不中断的纠错)测试:用户在某轮回复进行中发一条引导,
// 引擎不打断本轮,而是把它作为 user 消息追加进模型下一次请求。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"felix/agent"
)

// 记录每次请求体的辅助:返回 server 与「取第 n 次请求 messages」的方法
type reqRecorder struct {
	mu     sync.Mutex
	bodies []map[string]any
}

func (r *reqRecorder) add(b map[string]any) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bodies = append(r.bodies, b)
	return len(r.bodies)
}

func (r *reqRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bodies)
}

// messages 取第 n 次(从 0 开始)请求的 messages
func (r *reqRecorder) messages(n int) []any {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n >= len(r.bodies) {
		return nil
	}
	msgs, _ := r.bodies[n]["messages"].([]any)
	return msgs
}

// 场景一:模型已经输出了最终答复(无工具调用),此时用户投递引导 →
// 本轮答复留作中间产物,紧接着再发一次请求,该请求的末尾就是这条引导。
func TestInjectGuidanceContinuesAfterFinalAnswer(t *testing.T) {
	isolateAppData(t)
	rec := &reqRecorder{}
	firstStarted := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := rec.add(body)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			// 第一次请求挂住,给测试留出注入引导的时间窗
			once.Do(func() { close(firstStarted) })
			<-release
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"我先按自己的理解做了"}}]}`+"\n\n")
		} else {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"已按引导调整"}}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	a := newTestApp(t)
	conv := "conv-guide-1"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, nil)
	col := newEvCollector()
	a.emitHook = col.hook()

	go a.StartStream(StreamRequest{Prompt: "做点事", ConvId: conv, RequestId: "req-guide-1", Model: "mock-model"})
	select {
	case <-firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("第一次请求未到达")
	}
	if got := a.InjectGuidance(conv, "req-guide-1", "q", "别用 Python,改用 Go 实现", nil, nil); got == "" {
		t.Fatal("进行中的请求应接受引导")
	}
	close(release)
	if !col.waitEnded(5 * time.Second) {
		t.Fatal("流未结束")
	}

	if rec.count() != 2 {
		t.Fatalf("请求次数 = %d,引导应触发第二次请求", rec.count())
	}
	msgs := rec.messages(1)
	if len(msgs) == 0 {
		t.Fatal("第二次请求没有消息")
	}
	last, _ := msgs[len(msgs)-1].(map[string]any)
	if last["role"] != "user" || !strings.Contains(fmt.Sprint(last["content"]), "改用 Go") {
		t.Fatalf("第二次请求末尾不是引导消息: %v", last)
	}
	// 上一轮的答复要保留在消息序列里(引导是补充,不是重来)
	var hasPrev bool
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		if mm["role"] == "assistant" && strings.Contains(fmt.Sprint(mm["content"]), "我先按自己的理解做了") {
			hasPrev = true
		}
	}
	if !hasPrev {
		t.Fatal("被引导的那轮答复应从消息序列里保留")
	}
	// 事件里要能看到引导已被消费
	if ev := col.waitKind("guidance", time.Second); ev == nil || !strings.Contains(ev.Content, "改用 Go") {
		t.Fatalf("缺少 guidance 事件: %v", ev)
	}
}

// 场景二:模型正在跑工具循环时投递引导 → 下一轮请求(工具执行完那一轮)
// 的消息末尾带上引导,本轮已产生的工具调用与结果不受影响。
func TestInjectGuidanceDuringToolLoop(t *testing.T) {
	isolateAppData(t)
	rec := &reqRecorder{}
	firstStarted := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := rec.add(body)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			once.Do(func() { close(firstStarted) })
			<-release
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"先看看目录"}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ls","arguments":""}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\".\"}"}}]}}]}`+"\n\n")
		} else {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"好"}}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	a := newTestApp(t)
	conv := "conv-guide-2"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, nil)
	col := newEvCollector()
	a.emitHook = col.hook()

	go a.StartStream(StreamRequest{Prompt: "看看目录", ConvId: conv, RequestId: "req-guide-2", Model: "mock-model"})
	select {
	case <-firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("第一次请求未到达")
	}
	if got := a.InjectGuidance(conv, "req-guide-2", "q", "只看根目录,别递归", nil, nil); got == "" {
		t.Fatal("进行中的请求应接受引导")
	}
	close(release)
	if !col.waitEnded(5 * time.Second) {
		t.Fatal("流未结束")
	}

	if rec.count() < 2 {
		t.Fatalf("请求次数 = %d,工具轮次后应有下一次请求", rec.count())
	}
	msgs := rec.messages(1)
	last, _ := msgs[len(msgs)-1].(map[string]any)
	if last["role"] != "user" || !strings.Contains(fmt.Sprint(last["content"]), "别递归") {
		t.Fatalf("工具轮次后的请求末尾不是引导消息: %v", last)
	}
	// 工具往返结构必须完整保留在引导之前
	var sawTool bool
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		if mm["role"] == "tool" {
			sawTool = true
		}
	}
	if !sawTool {
		t.Fatal("引导不应破坏工具往返消息")
	}
}

// 场景三:没有正在运行的请求时注入返回空串(前端保留原消息)
func TestInjectGuidanceWithoutRunningStream(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	if got := a.InjectGuidance("conv-idle", "idle", "q", "随便说说", nil, nil); got != "" {
		t.Fatal("没有运行中的请求时应返回空串")
	}
	if got := a.InjectGuidance("", "idle", "q", "空对话", nil, nil); got != "" {
		t.Fatal("空对话 id 应返回空串")
	}
	if got := a.InjectGuidance("conv-idle", "idle", "q", "   ", nil, nil); got != "" {
		t.Fatal("空白引导应返回空串")
	}
}

// 场景四:引导带附件 → 附件只把路径清单拼进引导文本(与普通发送同构),
// 模型在下一轮请求里就能看到这些路径;返回的注入文本要包含它,
// 前端用投递 id 关联原始附件，完整引导文本供 Loop 恢复。
func TestInjectGuidanceWithAttachments(t *testing.T) {
	isolateAppData(t)
	rec := &reqRecorder{}
	firstStarted := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := rec.add(body)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			once.Do(func() { close(firstStarted) })
			<-release
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"先按自己的理解做"}}]}`+"\n\n")
		} else {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"已按引导调整"}}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	a := newTestApp(t)
	conv := "conv-guide-attach"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, nil)
	col := newEvCollector()
	a.emitHook = col.hook()

	file := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(file, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	go a.StartStream(StreamRequest{Prompt: "做点事", ConvId: conv, RequestId: "req-guide-attach", Model: "mock-model"})
	select {
	case <-firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("第一次请求未到达")
	}
	injected := a.InjectGuidance(conv, "req-guide-attach", "q", "参考这个文件", nil, []agent.FileInput{{Path: file, Name: "notes.md"}})
	if injected == "" {
		t.Fatal("带附件的引导应被接受")
	}
	if !strings.Contains(injected, file) {
		t.Fatalf("注入文本应包含附件路径清单,got %q", injected)
	}
	close(release)
	if !col.waitEnded(5 * time.Second) {
		t.Fatal("流未结束")
	}

	if rec.count() < 2 {
		t.Fatalf("请求次数 = %d,引导应触发下一次请求", rec.count())
	}
	msgs := rec.messages(1)
	last, _ := msgs[len(msgs)-1].(map[string]any)
	if last["role"] != "user" || !strings.Contains(fmt.Sprint(last["content"]), file) {
		t.Fatalf("下一次请求末尾应是带附件清单的引导: %v", last)
	}
	// 事件里的文案必须与实际注入文本一致:同一条投递的 id 和完整文本都应一致
	if ev := col.waitKind("guidance", time.Second); ev == nil || ev.Content != injected || ev.GuidanceID != "q" {
		t.Fatalf("guidance 事件内容应与注入文本一致: %v", ev)
	}
}

// 只带附件、不写正文的引导也应能投递(清单就是全部内容)。
func TestInjectGuidanceAttachmentOnly(t *testing.T) {
	isolateAppData(t)
	rec := &reqRecorder{}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := rec.add(body)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			once.Do(func() { close(started) })
			<-release
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"好"}}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	a := newTestApp(t)
	conv := "conv-guide-attach-only"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, nil)
	col := newEvCollector()
	a.emitHook = col.hook()

	file := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(file, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	go a.StartStream(StreamRequest{Prompt: "做点事", ConvId: conv, RequestId: "req-guide-attach-only", Model: "mock-model"})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("第一次请求未到达")
	}
	injected := a.InjectGuidance(conv, "req-guide-attach-only", "q", "", nil, []agent.FileInput{{Path: file, Name: "notes.md"}})
	if injected == "" {
		t.Fatal("只带附件的引导应被接受")
	}
	if !strings.Contains(injected, file) {
		t.Fatalf("注入文本应只有附件清单,got %q", injected)
	}
	close(release)
	col.waitEnded(5 * time.Second)
}
