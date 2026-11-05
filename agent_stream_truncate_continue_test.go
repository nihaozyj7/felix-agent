package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// 现场回归(2026-11):上游 56 秒后断流,只留下一句引子「现在重写设置面板:…配置:」,
// 既没有 finish_reason 也没有 usage。此时「自动续跑」开关是关着的,旧逻辑整块跳过
// 检测,半截正文被原样 emit 成 done,前端看起来就是「回复突然停在半句」。
// 现在硬性截断必须无条件续跑,并让用户看到 auto_continue 提示。
func TestRunAgentHardTruncationContinuesWhenSwitchOff(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	round := 0
	var firstReq string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		round++
		if round == 1 {
			var buf map[string]any
			_ = json.Unmarshal(body, &buf)
			b, _ := json.Marshal(buf["messages"])
			firstReq = string(b)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if round == 1 {
			// 只有半句正文,写完直接断开:无 finish_reason、无 [DONE]、无 usage
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"现在重写设置面板:单列分类布局、纯浅色主题、热键冲突检测、托盘行为与取色键配置:"}}]}`+"\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			return
		}
		// 续跑轮:把正文写完
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"设置面板已经重写完成。"},"finish_reason":null}]}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	a := &App{ctx: context.Background(), toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	var mu sync.Mutex
	var doneEv, contEv *StreamEvent
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		switch ev.Kind {
		case "done":
			d := ev
			doneEv = &d
		case "auto_continue":
			c := ev
			contEv = &c
		}
	}

	// AutoContinue=false:开关只关掉「语义判定」,不该连带关掉硬故障续跑
	a.runAgent(StreamRequest{Prompt: "重写设置面板", ConvId: "test-conv", RequestId: "req-hard-trunc"},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}, AutoContinue: false},
		srv.URL, "k", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	if round < 2 {
		t.Fatalf("断流后应自动续跑(至少两次请求), got %d", round)
	}
	if contEv == nil {
		t.Fatal("应发出 auto_continue 事件,让用户看到「已自动继续」")
	}
	if !strings.Contains(contEv.Content, "中断") {
		t.Errorf("auto_continue 文案应说明回复被中断, got %q", contEv.Content)
	}
	if doneEv == nil {
		t.Fatal("未收到 done 事件")
	}
	if !strings.Contains(doneEv.Content, "设置面板已经重写完成") {
		t.Errorf("done 应包含续跑后的正文, got %q", doneEv.Content)
	}
	// 续跑必须把半截正文回填进上文,并注入继续指令,否则模型会从零重写
	if !strings.Contains(firstReq, "首轮请求") && !strings.Contains(firstReq, "重写设置面板") {
		t.Errorf("首轮请求异常: %s", firstReq)
	}
}

// 断流但正文以冒号结尾、且上游把流「正常」收尾(有 finish_reason、无 [DONE] 之外的
// 一致信号):本地规则应识别为截断,不依赖模型语义判定。
func TestRunAgentHeuristicTruncationContinuesWithoutJudgeCall(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	var judgeCalls int
	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		// 非流式请求 = 语义判定调用
		if !strings.Contains(string(body), `"stream":true`) {
			judgeCalls++
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"{\"abnormal\":false,\"reason\":\"看起来完整\"}"}}]}`)
			return
		}
		round++
		w.Header().Set("Content-Type", "text/event-stream")
		if round == 1 {
			// 流正常收尾(finish_reason=stop + [DONE]),但正文停在冒号上
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"配置项如下:"},"finish_reason":null}]}`+"\n\n")
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"配置项 A、B、C 已就绪。"},"finish_reason":null}]}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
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

	a.runAgent(StreamRequest{Prompt: "列出配置项", ConvId: "test-conv", RequestId: "req-heuristic"},
		Settings{APIServer: srv.URL, APIKey: "k", DefaultModel: "mock-model", Models: []string{"mock-model"}, AutoContinue: true},
		srv.URL, "k", "mock-model")

	mu.Lock()
	defer mu.Unlock()
	if round < 2 {
		t.Fatalf("以冒号结尾的正文应触发续跑, got 请求数 %d", round)
	}
	if judgeCalls != 0 {
		t.Errorf("本地规则已定性,不该再花一次语义判定, got %d 次", judgeCalls)
	}
	if doneEv == nil || !strings.Contains(doneEv.Content, "已就绪") {
		t.Errorf("done 应包含续跑后的正文, got %+v", doneEv)
	}
}
