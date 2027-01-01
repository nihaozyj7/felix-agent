package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"felix/agent"
)

// collectCompactEvents 收集手动压缩进度事件(测试注入 emitHook)。
type collectCompactEvents struct {
	mu   sync.Mutex
	list []CompactProgressEvent
}

func (c *collectCompactEvents) hook(ev CompactProgressEvent) {
	c.mu.Lock()
	c.list = append(c.list, ev)
	c.mu.Unlock()
}

func (c *collectCompactEvents) all() []CompactProgressEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]CompactProgressEvent(nil), c.list...)
}

// TestCompressContextProgressEvents 手动压缩必须全程推送结构化进度:
// 起点带时间戳、中途有段进度(带分母)、终态带摘要与覆盖条数。
func TestCompressContextProgressEvents(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	fake := &autoCompactLLM{}
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()
	if err := app.SaveConfig(Settings{
		APIServer: srv.URL, Models: []string{"main-model"},
		DefaultModel: "main-model", TitleModel: "main-model",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	col := &collectCompactEvents{}
	app.compactEmitHook = col.hook

	var history []agent.ChatMsg
	for i := 0; i < 4; i++ {
		history = append(history,
			agent.ChatMsg{Role: "user", Content: "需求" + string(rune('A'+i)) + ":" + strings.Repeat("细节要求。", 200)},
			agent.ChatMsg{Role: "assistant", Content: "回复" + string(rune('A'+i)) + ":" + strings.Repeat("说明内容。", 200)})
	}
	if _, err := app.CompressContext(ContextCompressRequest{
		ConvId: "ct-progress", History: history, Model: "main-model",
	}); err != nil {
		t.Fatalf("CompressContext: %v", err)
	}
	evs := col.all()
	if len(evs) < 3 {
		t.Fatalf("进度事件只有 %d 条: %+v", len(evs), evs)
	}
	first, last := evs[0], evs[len(evs)-1]
	if first.StartedAt <= 0 {
		t.Errorf("首条事件应带起始时间戳: %+v", first)
	}
	if first.Finished {
		t.Errorf("首条事件不该是终态: %+v", first)
	}
	// 中途必须出现「已读完 N/M 段」这类带分母的进度,否则前端只能显示一句静态文案
	var sawRead bool
	for _, ev := range evs {
		if ev.ConvId != "ct-progress" {
			t.Errorf("事件 convId = %q", ev.ConvId)
		}
		if ev.Phase == "read" && ev.Done > 0 && ev.Total > 0 {
			sawRead = true
		}
	}
	if !sawRead {
		t.Errorf("没有带段进度的 read 事件: %+v", evs)
	}
	if !last.Finished || last.Error != "" || last.Summary == "" || last.CoveredCount <= 0 || last.Removed <= 0 {
		t.Errorf("终态事件不完整: %+v", last)
	}
	if last.DurationMs <= 0 {
		t.Errorf("终态应带耗时: %+v", last)
	}
	// 结束后运行表必须清空,否则下一次压缩会被「已有压缩在进行」挡住
	if st := app.CompactStatus("ct-progress"); st.ConvId != "" {
		t.Errorf("结束后 CompactStatus 仍返回运行态: %+v", st)
	}
}

// blockingCompactLLM 第一个请求就一直挂着,直到测试放行(release)。
// 注意不能等 r.Context().Done():客户端取消只关连接,服务端要等下一次读写才感知,
// handler 干等会挂住 httptest.Server.Close。
type blockingCompactLLM struct {
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (b *blockingCompactLLM) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b.once.Do(func() { close(b.started) })
		<-b.release
	}
}

// TestCompressContextCancel 手动压缩可中途取消:返回「已取消压缩」,终态事件标记 canceled。
func TestCompressContextCancel(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	block := &blockingCompactLLM{started: make(chan struct{}), release: make(chan struct{})}
	srv := httptest.NewServer(block.handler())
	defer srv.Close()
	defer close(block.release)
	if err := app.SaveConfig(Settings{
		APIServer: srv.URL, Models: []string{"main-model"},
		DefaultModel: "main-model", TitleModel: "main-model",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	col := &collectCompactEvents{}
	app.compactEmitHook = col.hook

	var history []agent.ChatMsg
	for i := 0; i < 4; i++ {
		history = append(history,
			agent.ChatMsg{Role: "user", Content: "需求" + string(rune('A'+i)) + ":" + strings.Repeat("细节要求。", 200)},
			agent.ChatMsg{Role: "assistant", Content: "回复" + string(rune('A'+i)) + ":" + strings.Repeat("说明内容。", 200)})
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := app.CompressContext(ContextCompressRequest{
			ConvId: "ct-cancel", History: history, Model: "main-model",
		})
		errCh <- err
	}()

	<-block.started // 模型调用已发出 → 压缩确实在跑
	if st := app.CompactStatus("ct-cancel"); st.ConvId != "ct-cancel" || st.StartedAt <= 0 {
		t.Errorf("运行中 CompactStatus 应有状态: %+v", st)
	}
	if !app.CancelCompact("ct-cancel") {
		t.Fatal("CancelCompact 应返回 true")
	}
	err := <-errCh
	if err == nil || !strings.Contains(err.Error(), "已取消") {
		t.Fatalf("取消后应返回「已取消压缩」,得到 %v", err)
	}
	evs := col.all()
	last := evs[len(evs)-1]
	if !last.Finished || !last.Canceled {
		t.Errorf("终态事件应标记 canceled: %+v", last)
	}
}

// TestCompactCardEvents 自动压缩(引擎发起)要在气泡里包成一张虚拟工具卡片:
// tool_begin → tool_progress… → tool_result,并且结果不进入模型消息。
func TestCompactCardEvents(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := NewApp()
	fake := &autoCompactLLM{}
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()
	if err := app.SaveConfig(Settings{
		APIServer: srv.URL, Models: []string{"main-model"},
		DefaultModel: "main-model", TitleModel: "main-model",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	var mu sync.Mutex
	var events []agent.StreamEvent
	app.emitHook = func(ev agent.StreamEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	var history []agent.ChatMsg
	for i := 0; i < 4; i++ {
		history = append(history,
			agent.ChatMsg{Role: "user", Content: "需求" + string(rune('A'+i)) + ":" + strings.Repeat("细节要求。", 200)},
			agent.ChatMsg{Role: "assistant", Content: "回复" + string(rune('A'+i)) + ":" + strings.Repeat("说明内容。", 200)})
	}
	msgs := agent.BuildAgentMessages(history, "", 0, "")
	ctx := context.WithValue(context.Background(), agent.HostKey, agent.Host(app))
	ctx = context.WithValue(ctx, agent.RequestIdKey, "req-card")
	ctx = context.WithValue(ctx, agent.ModelKey, "main-model")
	ctx = agent.WithCompactRound(agent.WithCompactReason(ctx, "threshold"), 2)

	if removed, covered, summary := app.Compact(ctx, "ct-card", srv.URL, "", &msgs, 0); removed <= 0 || covered <= 0 || summary == "" {
		t.Fatalf("Compact 结果 removed=%d covered=%d summary 空=%v", removed, covered, summary == "")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) < 3 {
		t.Fatalf("卡片事件只有 %d 条", len(events))
	}
	begin, last := events[0], events[len(events)-1]
	if begin.Kind != "tool_begin" || begin.Tool != compactToolName || begin.ToolLabel == "" {
		t.Errorf("首个事件应是压缩卡的 tool_begin: %+v", begin)
	}
	if begin.Round != 2 {
		t.Errorf("卡片应落在压缩发生的轮次(2),得到 %d", begin.Round)
	}
	var sawProgress bool
	for _, ev := range events[1 : len(events)-1] {
		if ev.Kind == "tool_progress" && ev.SegId == begin.SegId && ev.Result != "" {
			sawProgress = true
		}
	}
	if !sawProgress {
		t.Errorf("中间应有带进度文本的 tool_progress: %+v", events)
	}
	if last.Kind != "tool_result" || last.SegId != begin.SegId || last.Error != "" ||
		!strings.Contains(last.Result, "已压缩") {
		t.Errorf("终态应是同一张卡片的成功 tool_result: %+v", last)
	}
	// 压缩卡片只是渲染层:结果不能出现在模型消息里
	for _, m := range msgs {
		if c, _ := m["content"].(string); strings.Contains(c, "已压缩") {
			t.Errorf("压缩卡片文案不应进入模型消息: %q", c)
		}
	}
}
