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
)

/* 输出预算耗尽(finish_reason=length)的收尾行为:
 * 以前一律发 done,用户看到「干等几分钟后任务静默结束、一个字都没输出」;
 * 现在发 error,已生成内容保留 + 气泡挂常驻提示与「继续」按钮。 */

// lengthFinishServer 造一个以 finish_reason=length 收尾的 mock 服务。
// content 为空表示本轮零产出;usageJSON 为空表示不下发 usage。
func lengthFinishServer(t *testing.T, content, usageJSON string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		if content != "" {
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":%q}}]}`+"\n\n", content)
		}
		if usageJSON != "" {
			fmt.Fprintf(w, `data: {"choices":[],"usage":%s}`+"\n\n", usageJSON)
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"length"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
}

// runLengthCase 跑一次 runAgent 并回收全部事件。
func runLengthCase(t *testing.T, srv *httptest.Server, maxOutput int) (events []StreamEvent) {
	t.Helper()
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, ev)
	}
	a.runAgent(StreamRequest{Prompt: "测试输出截断", ConvId: "test-conv", RequestId: "req-1", MaxOutputTokens: maxOutput},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}},
		srv.URL, "k", "mock-model")
	mu.Lock()
	defer mu.Unlock()
	return append([]StreamEvent(nil), events...)
}

func pickEvent(events []StreamEvent, kind string) *StreamEvent {
	for i := range events {
		if events[i].Kind == kind {
			return &events[i]
		}
	}
	return nil
}

// 本轮零产出 + length(思考吃满预算):必须是 error 而不是 done,
// 文案要说清原因、当前上限,并指向「继续」重试。
func TestLengthFinishEmptyOutputEmitsError(t *testing.T) {
	srv := lengthFinishServer(t, "", `{"prompt_tokens":56155,"completion_tokens":32000,"reasoning_tokens":32000}`)
	defer srv.Close()

	events := runLengthCase(t, srv, 32000)

	if ev := pickEvent(events, "done"); ev != nil {
		t.Fatalf("输出被截断且零产出时不该发 done, got content %q", ev.Content)
	}
	errEv := pickEvent(events, "error")
	if errEv == nil {
		t.Fatal("输出被截断且零产出时应发 error 事件")
	}
	for _, want := range []string{"没有产出任何正文", "32000 tokens", "继续"} {
		if !strings.Contains(errEv.Error, want) {
			t.Errorf("error 文案缺少 %q:\n%s", want, errEv.Error)
		}
	}
	// 首行是提示条标题,必须自带结论,不能靠详情才看懂
	if first, _, _ := strings.Cut(errEv.Error, "\n"); !strings.Contains(first, "输出预算被耗尽") {
		t.Errorf("error 首行应直接说明原因, got %q", first)
	}
}

// 本轮有正文 + length:正文照常流给前端(内容不丢),收尾仍是 error 并说明被截断。
func TestLengthFinishWithContentKeepsTextAndEmitsError(t *testing.T) {
	srv := lengthFinishServer(t, "写到一半的回复", `{"prompt_tokens":100,"completion_tokens":8000}`)
	defer srv.Close()

	events := runLengthCase(t, srv, 0)

	var streamed strings.Builder
	for _, ev := range events {
		if ev.Kind == "text_delta" {
			streamed.WriteString(ev.Delta)
		}
	}
	if !strings.Contains(streamed.String(), "写到一半的回复") {
		t.Errorf("截断前已生成的正文必须照常流到前端, got %q", streamed.String())
	}
	if ev := pickEvent(events, "done"); ev != nil {
		t.Fatal("输出被截断时不该发 done")
	}
	errEv := pickEvent(events, "error")
	if errEv == nil {
		t.Fatal("输出被截断时应发 error 事件")
	}
	if !strings.Contains(errEv.Error, "达到输出上限被截断") {
		t.Errorf("有正文时的文案应说明被截断, got %q", errEv.Error)
	}
	// 未设置输出上限时不能编造数字
	if !strings.Contains(errEv.Error, "未设置") {
		t.Errorf("未配置输出上限时应说明由上游默认预算决定, got %q", errEv.Error)
	}
}

// 正常收尾(stop)不受影响:length 的判定不能误伤普通结束。
func TestStopFinishStillEmitsDone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		writeStreamReply(w, "正常结束。", "stop", true)
	}))
	defer srv.Close()

	events := runLengthCase(t, srv, 32000)

	if ev := pickEvent(events, "error"); ev != nil {
		t.Fatalf("stop 收尾不该发 error, got %q", ev.Error)
	}
	doneEv := pickEvent(events, "done")
	if doneEv == nil {
		t.Fatal("stop 收尾应发 done")
	}
	if !strings.Contains(doneEv.Content, "正常结束") {
		t.Errorf("done.Content 缺少正文, got %q", doneEv.Content)
	}
}
