package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

/* 协同 agent(R2):宿主适配(工具集隔离、人机交互降级)与一次真实运行(SSE mock)。 */

func newCollabTestApp(t *testing.T) *App {
	t.Helper()
	isolateAppData(t)
	a := NewApp()
	a.ctx = context.Background()
	// 测试不在 Wails 生命周期里:事件走钩子,不碰 runtime.EventsEmit
	a.emitHook = func(StreamEvent) {}
	a.collabEmitHook = func(CollabEvent) {}
	return a
}

func TestCollabHostToolIsolation(t *testing.T) {
	a := newCollabTestApp(t)
	h := &collabHost{app: a, mainConv: "main-1", agentId: "cl-1"}
	names := map[string]bool{}
	for _, s := range h.ToolSchemas(nil, "m", false) {
		fn, _ := s["function"].(map[string]any)
		if n, _ := fn["name"].(string); n != "" {
			names[n] = true
		}
	}
	if names["agent_spawn"] || names["agent_send"] || names["agent_inbox"] || names["agent_stop"] {
		t.Fatalf("协同 agent 不应看到派单类工具: %v", names)
	}
	if _, ok := h.FindTool("agent_spawn"); ok {
		t.Fatal("协同 agent 不应能 FindTool(agent_spawn)")
	}
	if _, err := h.ExecuteTool(context.Background(), "agent_spawn", json.RawMessage(`{"task":"x"}`)); err == nil {
		t.Fatal("协同 agent 调 agent_spawn 应报错(不允许递归派生)")
	}
}

func TestCollabHostInteractiveDegraded(t *testing.T) {
	a := newCollabTestApp(t)
	h := &collabHost{app: a, mainConv: "main-2", agentId: "cl-2"}
	if h.AskTool(context.Background(), agentStreamEvent(), "write", "{}") {
		t.Fatal("协同 agent 无人值守:需要确认的调用应被拒绝")
	}
	if !h.AskLoop(context.Background(), StreamRequest{}, "循环") {
		t.Fatal("协同 agent 的循环检测应直接继续(刹车是销毁按钮)")
	}
	if _, err := h.AskForm(context.Background(), "cl-2", "r", "c", "{}"); err == nil {
		t.Fatal("协同 agent 应无法向用户发表单")
	}
	// 越界写不弹确认条(交给工具自身的归属校验失败)
	if got := h.OutsideWriteTarget("write", json.RawMessage(`{"path":"C:/x.txt"}`), "C:/ws"); got != "" {
		t.Fatalf("协同 agent 不应触发越界确认: %q", got)
	}
}

// agentStreamEvent 构造一个用于 AskTool 的事件(内容不参与判定)。
func agentStreamEvent() StreamEvent { return StreamEvent{Kind: "tool_begin"} }

func TestRenderCollabInbox(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, _ := m.spawn(conv, "助手", "把文档写完")
	other, _ := m.spawn(conv, "另一个", "别的事")
	text := renderCollabInbox(m, conv, []collabMsg{
		{From: collabMain, To: ag.ID, Kind: collabKindTask, Text: "把文档写完"},
		{From: collabMain, To: ag.ID, Kind: collabKindAnswer, Text: "用中文写"},
		{From: other.ID, To: ag.ID, Kind: collabKindNote, Text: "我这边改完了"},
	})
	for _, want := range []string{"## 你的任务", "## 主对话对你问题的回复", "来自 另一个 的消息", "我这边改完了"} {
		if !strings.Contains(text, want) {
			t.Fatalf("渲染缺 %q:\n%s", want, text)
		}
	}
	if renderCollabInbox(m, conv, nil) != "" {
		t.Fatal("没有来信时应返回空串")
	}
}

func TestCollabHistoryRoundTrip(t *testing.T) {
	turns := []collabTurn{{Role: "user", Text: "任务"}, {Role: "assistant", Text: "结论"}, {Role: "user", Text: "  "}}
	msgs := collabHistory(turns)
	if len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].Content != "结论" {
		t.Fatalf("历史还原异常: %+v", msgs)
	}
}

// 一次完整运行:mock 两轮(工具 + 正文),验证正文进了历史、状态回到 idle。
func TestCollabStartRunsAndRecordsAnswer(t *testing.T) {
	a := newCollabTestApp(t)
	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		round++
		if round == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ls","arguments":""}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\".\"}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"协同任务完成:已写三章","reasoning_content":""}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	cfg := defaultSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	cfg.DefaultModel = "mock-model"
	cfg.Models = []string{"mock-model"}
	cfg.PermissionMode = "auto"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	m := a.CollabManager()
	conv := "main-run"
	ag, err := m.spawn(conv, "写手", "写三章文档")
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	started, err := a.collabStart(conv, ag.ID)
	if err != nil || !started {
		t.Fatalf("collabStart = %v, %v", started, err)
	}
	// 等它跑完(状态离开 running)
	deadline := time.Now().Add(10 * time.Second)
	var v collabAgentView
	for time.Now().Before(deadline) {
		v, _ = m.get(conv, ag.ID)
		if v.Status != collabStatusRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v.Status != collabStatusIdle {
		t.Fatalf("跑完后状态应为 idle,得到 %q(最后活动 %q)", v.Status, v.LastLine)
	}
	var hasAnswer bool
	for _, turn := range v.Turns {
		if turn.Role == "assistant" && strings.Contains(turn.Text, "已写三章") {
			hasAnswer = true
		}
	}
	if !hasAnswer {
		t.Fatalf("正文应进入协同 agent 的历史: %+v", v.Turns)
	}
	// 再启一次:没有新来信 → 不跑
	if started, _ := a.collabStart(conv, ag.ID); started {
		t.Fatal("没有新消息时不应重复启动")
	}
	// 已销毁的不能再启动
	m.stop(conv, ag.ID, "")
	if _, err := a.collabStart(conv, ag.ID); err == nil {
		t.Fatal("已销毁的 agent 启动应报错")
	}
}

// 协同 agent 的工作区必须映射回主对话(共享工作区,不另建目录)。
func TestCollabWorkspaceSharedWithMain(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-ws"
	mainWS, err := workspaceFor(conv)
	if err != nil {
		t.Fatal(err)
	}
	m := a.CollabManager()
	ag, _ := m.spawn(conv, "助手", "任务")
	got, err := workspaceFor(ag.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != mainWS {
		t.Fatalf("协同 agent 工作区应与主对话相同: %q vs %q", got, mainWS)
	}
}

// 协同关闭(CollabMaxAgents = 0)时,协同工具不应注入给模型的工具 schema;
// 开启时(默认 5)两侧可见性仍按身份隔离。plan 不属于协同工具,关闭时照常可见。
func TestCollabOffHidesCollabTools(t *testing.T) {
	names := func(a *App, forCollab bool) map[string]bool {
		var schemas []map[string]any
		if forCollab {
			h := &collabHost{app: a, mainConv: "main-off", agentId: "cl-off"}
			schemas = h.ToolSchemas(nil, "m", false)
		} else {
			schemas = a.ToolSchemas(nil, "m", false)
		}
		out := map[string]bool{}
		for _, s := range schemas {
			fn, _ := s["function"].(map[string]any)
			if n, _ := fn["name"].(string); n != "" {
				out[n] = true
			}
		}
		return out
	}

	a := newCollabTestApp(t)
	// 默认开启:主对话看到派单类,协同侧看不到
	on := names(a, false)
	for n := range collabToolNames {
		if n == "agent_ask" || n == "agent_report" {
			if on[n] {
				t.Errorf("协同开启时主对话不应看到 %s", n)
			}
			continue
		}
		if !on[n] {
			t.Errorf("协同开启时主对话应看到 %s", n)
		}
	}

	cfg := a.loadSettings()
	cfg.CollabMaxAgents = 0
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	for _, forCollab := range []bool{false, true} {
		got := names(a, forCollab)
		for n := range collabToolNames {
			if got[n] {
				t.Errorf("协同关闭时(forCollab=%v)不应注入 %s", forCollab, n)
			}
		}
		// plan 本来就只给主对话(collabMainOnlyTools),协同侧看不到与协同开关无关
		if !forCollab && !got["plan"] {
			t.Error("协同关闭不应影响非协同工具 plan")
		}
	}
}

// captureCollabRequest 跑一轮协同 agent,返回它发出的第一个请求体。
// mainModel / mainThinking 模拟主对话当前的模型与思考强度(经 SetConversationModel /
// SetConversationThinking 写入,与前端下拉切换同一条路径)。
func captureCollabRequest(t *testing.T, cfg Settings, mainModel, mainThinking string) map[string]any {
	t.Helper()
	a := newCollabTestApp(t)
	var mu sync.Mutex
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		if body == nil {
			body = b
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	const conv = "main-mt"
	if mainModel != "" {
		a.SetConversationModel(conv, mainModel)
	}
	if mainThinking != "" {
		a.SetConversationThinking(conv, mainThinking)
	}
	m := a.CollabManager()
	ag, err := m.spawn(conv, "助手", "测试")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := a.collabStart(conv, ag.ID); !ok || err != nil {
		t.Fatalf("collabStart = %v, %v", ok, err)
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if v, _ := m.get(conv, ag.ID); v.Status != collabStatusRunning {
			mu.Lock()
			defer mu.Unlock()
			if body == nil {
				t.Fatal("没有捕获到协同 agent 的模型请求")
			}
			return body
		}
	}
	t.Fatal("协同 agent 未结束")
	return nil
}

// 协同 agent 的模型与思考强度:设置里指定了就用指定的,没指定就跟随主对话当前
// 模型与思考强度(两者可分别指定 / 分别跟随),都没有时思考回退默认档。
func TestCollabModelAndThinking(t *testing.T) {
	base := defaultSettings()
	base.Models = []string{"deepseek-chat", "deepseek-v4-pro"}
	base.DefaultModel = "deepseek-chat"
	base.DefaultThinking = "medium"
	cases := []struct {
		name         string
		mutate       func(*Settings)
		mainModel    string
		mainThinking string
		wantModel    string
		wantType     string // thinking.type:enabled / disabled / ""(不下发思考参数)
		wantEffort   string // reasoning_effort;"" = 不下发
	}{
		{name: "未设置时跟随主对话模型与思考强度", mainModel: "deepseek-v4-pro", mainThinking: "low",
			wantModel: "deepseek-v4-pro", wantType: "enabled", wantEffort: "low"},
		{name: "设置里指定协同模型与思考强度", mutate: func(c *Settings) { c.CollabModel = "deepseek-v4-pro"; c.CollabThinking = "max" },
			mainModel: "deepseek-chat", mainThinking: "low",
			wantModel: "deepseek-v4-pro", wantType: "enabled", wantEffort: "max"},
		{name: "只指定协同模型,思考强度仍跟随主对话", mutate: func(c *Settings) { c.CollabModel = "deepseek-v4-pro" },
			mainModel: "deepseek-chat", mainThinking: "low",
			wantModel: "deepseek-v4-pro", wantType: "enabled", wantEffort: "low"},
		{name: "只指定思考强度,模型仍跟随主对话", mutate: func(c *Settings) { c.CollabThinking = "high" },
			mainModel: "deepseek-v4-pro", mainThinking: "low",
			wantModel: "deepseek-v4-pro", wantType: "enabled", wantEffort: "high"},
		{name: "指定关闭思考", mutate: func(c *Settings) { c.CollabThinking = "off" },
			mainModel: "deepseek-chat", mainThinking: "low",
			wantModel: "deepseek-chat", wantType: "disabled"},
		{name: "主对话没有记录时回退默认思考强度", mainModel: "deepseek-chat", mainThinking: "",
			wantModel: "deepseek-chat", wantType: "enabled", wantEffort: "high"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			if tc.mutate != nil {
				tc.mutate(&cfg)
			}
			body := captureCollabRequest(t, cfg, tc.mainModel, tc.mainThinking)
			if got, _ := body["model"].(string); got != tc.wantModel {
				t.Fatalf("请求模型=%q, 期望 %q", got, tc.wantModel)
			}
			th, _ := body["thinking"].(map[string]any)
			gotType, _ := th["type"].(string)
			if gotType != tc.wantType {
				t.Fatalf("thinking.type=%q, 期望 %q(请求体 %v)", gotType, tc.wantType, body)
			}
			if got, _ := body["reasoning_effort"].(string); got != tc.wantEffort {
				t.Fatalf("reasoning_effort=%q, 期望 %q", got, tc.wantEffort)
			}
		})
	}
}

// 主对话的思考强度必须能从后端读到(协同 agent 跟随它):StartStream 写入本次档位,
// 空值清掉记录(回退默认)。
func TestStartStreamRecordsConversationThinking(t *testing.T) {
	a := newCollabTestApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	cfg := defaultSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	cfg.Models = []string{"deepseek-chat"}
	cfg.DefaultModel = "deepseek-chat"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	a.StartStream(StreamRequest{Prompt: "x", ConvId: "c-th", RequestId: "r-th", Model: "deepseek-chat", Thinking: "low"})
	if got := a.CurrentThinking("c-th"); got != "low" {
		t.Fatalf("StartStream 后应记下思考强度 low,得到 %q", got)
	}
	a.SetConversationThinking("c-th", "")
	if got := a.CurrentThinking("c-th"); got != "" {
		t.Fatalf("清空后应读到空串,得到 %q", got)
	}
}

// 协同模型与思考强度设置:不在模型列表里的协同模型、非法档位一律清空(回退跟随主对话)。
func TestCollabModelSettingsNormalized(t *testing.T) {
	a := newCollabTestApp(t)
	cfg := defaultSettings()
	cfg.APIKey = "k"
	cfg.Models = []string{"m1"}
	cfg.CollabModel = "m2"       // 不在模型列表里 → 清空
	cfg.CollabThinking = "bogus" // 非法档位 → 清空
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	got := a.loadSettings()
	if got.CollabModel != "" || got.CollabThinking != "" {
		t.Fatalf("脏值应被清空为「跟随主对话」,得到 model=%q thinking=%q", got.CollabModel, got.CollabThinking)
	}
	cfg.CollabModel = "m1"
	cfg.CollabThinking = "high"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	got = a.loadSettings()
	if got.CollabModel != "m1" || got.CollabThinking != "high" {
		t.Fatalf("合法设置应保留,得到 model=%q thinking=%q", got.CollabModel, got.CollabThinking)
	}
}

func TestCollabInheritsStreamModel(t *testing.T) {
	a := newCollabTestApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "selected" {
			t.Errorf("请求模型=%q, err=%v", body.Model, err)
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	cfg := defaultSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	cfg.DefaultModel = "fallback"
	cfg.Models = []string{"fallback", "selected"}
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	const conv = "parent"
	a.StartStream(StreamRequest{Prompt: "测试", ConvId: conv, RequestId: "main-test", Model: "selected"})
	m := a.CollabManager()
	ag, err := m.spawn(conv, "助手", "测试")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := a.collabStart(conv, ag.ID); !ok || err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		v, _ := m.get(conv, ag.ID)
		if v.Status != collabStatusRunning {
			if v.Status != collabStatusIdle || v.Model != "selected" {
				t.Fatalf("状态=%s 模型=%s", v.Status, v.Model)
			}
			return
		}
	}
	t.Fatal("未结束")
}
