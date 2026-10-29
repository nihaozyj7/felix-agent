package main

// 级联(流程)测试:关联功能按真实使用流程串起来验证。
// 覆盖:完整对话→写文件→git 提交→回退;ask 权限确认流;循环检测流;
// 禁用工具流;未知工具流;记忆注入流;run_command AlwaysAsk;历史过滤与 system 前缀。

import (
	"context"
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
)

/* ================= 通用测试辅助 ================= */

// isolateAppData 隔离 APPDATA,避免测试污染真实用户配置
func isolateAppData(t *testing.T) {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())
}

func mustSettingsDir(t *testing.T) string {
	t.Helper()
	d, err := settingsDir()
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// newTestApp 构造带齐全字段的 App(测试注入 emitHook)
func newTestApp(t *testing.T) *App {
	t.Helper()
	a := &App{
		ctx:        context.Background(),
		toolAskMap: map[string]*toolAskEntry{},
		loopAskMap: map[string]chan bool{},
		mcp:        newMCPManager(),
	}
	// 与 NewApp 一致:注入内置 MCP server 构造器
	a.mcp.builtin = a.builtinMCPServer
	return a
}

// testWorkspacePath 返回对话已登记的工作区路径(未登记返回空)。
// 供测试替代已删除的 App.GetWorkspace:两者语义一致(只查询、不懒创建)。
func testWorkspacePath(convId string) string {
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return ""
	}
	p, _ := idx.get(convId)
	return p
}

// writeAppConfig 向隔离 APPDATA 写入指向 mock 服务器的设置
func writeAppConfig(t *testing.T, a *App, apiServer string, mutate func(*Settings)) {
	t.Helper()
	cfg := defaultSettings()
	cfg.APIServer = apiServer
	cfg.APIKey = "test-key"
	cfg.DefaultModel = "mock-model"
	cfg.Models = []string{"mock-model"}
	if mutate != nil {
		mutate(&cfg)
	}
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
}

// newAgentMock 模拟 OpenAI 兼容流式服务器:按请求轮次依次返回预定义帧。
// rounds[i] 的元素会逐行以 "data: <帧>\n\n" 发送,末尾补 [DONE]。
func newAgentMock(t *testing.T, rounds [][]string) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		mu.Lock()
		i := round
		round++
		mu.Unlock()
		if i >= len(rounds) {
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		for _, line := range rounds[i] {
			fmt.Fprint(w, "data: "+line+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

// evCollector 线程安全的事件收集器
type evCollector struct {
	mu    sync.Mutex
	evs   []StreamEvent
	ended chan struct{}
}

func newEvCollector() *evCollector {
	return &evCollector{ended: make(chan struct{})}
}

func (c *evCollector) hook() func(StreamEvent) {
	return func(ev StreamEvent) {
		c.mu.Lock()
		c.evs = append(c.evs, ev)
		end := ev.Kind == "done" || ev.Kind == "error"
		c.mu.Unlock()
		if end {
			select {
			case <-c.ended:
			default:
				close(c.ended)
			}
		}
	}
}

func (c *evCollector) events() []StreamEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]StreamEvent(nil), c.evs...)
}

// waitKind 等待指定类型事件出现(轮询)
func (c *evCollector) waitKind(kind string, timeout time.Duration) *StreamEvent {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, ev := range c.events() {
			if ev.Kind == kind {
				e := ev
				return &e
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// waitEnded 等待 done/error 事件
func (c *evCollector) waitEnded(timeout time.Duration) bool {
	select {
	case <-c.ended:
		return true
	case <-time.After(timeout):
		return false
	}
}

/* ================= 级联测试 ================= */

// 完整流程:创建对话工作区 → 发消息(agent 调 write 写文件)→ done →
// git 提交 → 修改文件 → 回退(文件与快照恢复)
func TestCascadeConversationWriteCommitRevert(t *testing.T) {
	isolateAppData(t)
	rounds := [][]string{
		{
			`{"choices":[{"delta":{"content":"先写入文件"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"write","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"notes.md\",\"content\":\"hello agent\"}"}}]}}]}`,
		},
		{
			`{"choices":[{"delta":{"content":"完成"}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5}}`,
		},
	}
	srv := newAgentMock(t, rounds)
	a := newTestApp(t)
	conv := "conv-full"
	if p := a.CreateWorkspace(conv); p == "" {
		t.Fatal("无工作区")
	}
	writeAppConfig(t, a, srv.URL, nil)
	collector := newEvCollector()
	a.emitHook = collector.hook()
	a.StartStream(StreamRequest{Prompt: "帮我写个 notes", ConvId: conv, RequestId: "req-full", Model: "mock-model"})

	// 事件序列:tool_call → tool_result → done;done.Content 含两轮正文(带分割线)
	var toolCall, toolResult *StreamEvent
	var done *StreamEvent
	for _, ev := range collector.events() {
		switch ev.Kind {
		case "tool_begin":
			toolCall = &ev
		case "tool_result":
			toolResult = &ev
		case "done":
			done = &ev
		}
	}
	if toolCall == nil || toolResult == nil {
		t.Fatalf("缺少工具事件: %+v", collector.events())
	}
	if toolResult.Error != "" {
		t.Fatalf("工具执行错误: %s", toolResult.Error)
	}
	if done == nil || done.Content != "先写入文件\n\n---\n\n完成" {
		t.Fatalf("done.Content = %q", done.Content)
	}
	if done.Usage == nil || done.Usage.PromptTokens != 10 || done.Usage.CompletionTokens != 5 {
		t.Fatalf("done.Usage = %+v", done.Usage)
	}
	// 文件确实写进工作区
	ws := testWorkspacePath(conv)
	data, err := os.ReadFile(filepath.Join(ws, "notes.md"))
	if err != nil || string(data) != "hello agent" {
		t.Fatalf("notes.md = %q err=%v", string(data), err)
	}
	// 提交
	r := a.CommitWorkspace(conv, "测试标题", "摘要", json.RawMessage(`[{"role":"user","content":"hi"}]`))
	if !r.Committed {
		t.Fatalf("提交失败: %+v", r)
	}
	// 修改文件 → 回退 → 内容恢复
	if err := os.WriteFile(filepath.Join(ws, "notes.md"), []byte("modified"), 0o644); err != nil {
		t.Fatal(err)
	}
	rv := a.RevertWorkspaceCode(conv, r.Hash)
	if !rv.Ok {
		t.Fatalf("回退失败: %+v", rv)
	}
	data, _ = os.ReadFile(filepath.Join(ws, "notes.md"))
	if string(data) != "hello agent" {
		t.Fatalf("回退后 = %q", string(data))
	}
}

// ask 权限流:permissionMode=ask 下写工具先弹 tool_ask;允许→写入,拒绝→不写
func TestCascadeAskPermissionWrite(t *testing.T) {
	isolateAppData(t)
	// 两个场景(允许/拒绝)各用两轮,共 4 轮
	first := []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"write","arguments":""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"secret.txt\",\"content\":\"data\"}"}}]}}]}`,
	}
	second := []string{
		`{"choices":[{"delta":{"content":"已写入"}}]}`,
		`{"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":3}}`,
	}
	rounds := [][]string{first, second, first, second}
	srv := newAgentMock(t, rounds)
	a := newTestApp(t)
	writeAppConfig(t, a, srv.URL, func(c *Settings) { c.PermissionMode = "ask" })
	// —— 允许路径 ——
	conv := "conv-ask"
	a.CreateWorkspace(conv)
	collector := newEvCollector()
	a.emitHook = collector.hook()
	go a.StartStream(StreamRequest{Prompt: "写文件", ConvId: conv, RequestId: "req-ask", Model: "mock-model"})
	ask := collector.waitKind("tool_ask", 5*time.Second)
	if ask == nil {
		t.Fatal("未收到 tool_ask 事件")
	}
	if ask.Tool != "write" {
		t.Fatalf("ask.Tool = %q", ask.Tool)
	}
	a.AnswerToolAsk(ask.CallId, true)
	if !collector.waitEnded(5 * time.Second) {
		t.Fatal("流未结束")
	}
	ws := testWorkspacePath(conv)
	if data, err := os.ReadFile(filepath.Join(ws, "secret.txt")); err != nil || string(data) != "data" {
		t.Fatalf("允许后文件 = %q err=%v", string(data), err)
	}

	// —— 拒绝路径 ——
	conv2 := "conv-ask2"
	a.CreateWorkspace(conv2)
	collector2 := newEvCollector()
	a.emitHook = collector2.hook()
	go a.StartStream(StreamRequest{Prompt: "写文件2", ConvId: conv2, RequestId: "req-ask2", Model: "mock-model"})
	ask2 := collector2.waitKind("tool_ask", 5*time.Second)
	if ask2 == nil {
		t.Fatal("未收到第二次 tool_ask")
	}
	a.AnswerToolAsk(ask2.CallId, false)
	if !collector2.waitEnded(5 * time.Second) {
		t.Fatal("第二次流未结束")
	}
	ws2 := testWorkspacePath(conv2)
	if _, err := os.Stat(filepath.Join(ws2, "secret.txt")); !os.IsNotExist(err) {
		t.Fatal("拒绝后文件仍被写入")
	}
	// 拒绝结果回填模型(tool_result 带"用户拒绝")
	var denied bool
	for _, ev := range collector2.events() {
		if ev.Kind == "tool_result" && strings.Contains(ev.Error, "拒绝") {
			denied = true
		}
	}
	if !denied {
		t.Fatal("未向模型回填拒绝信息")
	}
}

// 循环检测流:相同工具指纹出现 3 次 → loop_detected → AnswerLoop(false) 停止
func TestCascadeLoopDetection(t *testing.T) {
	isolateAppData(t)
	round := []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"a.txt\"}"}}]}}]}`,
	}
	var rounds [][]string
	for i := 0; i < 4; i++ {
		rounds = append(rounds, round)
	}
	srv := newAgentMock(t, rounds)
	a := newTestApp(t)
	conv := "conv-loop"
	ws := a.CreateWorkspace(conv)
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeAppConfig(t, a, srv.URL, nil)
	collector := newEvCollector()
	a.emitHook = collector.hook()
	go a.StartStream(StreamRequest{Prompt: "循环", ConvId: conv, RequestId: "req-loop", Model: "mock-model"})
	loop := collector.waitKind("loop_detected", 10*time.Second)
	if loop == nil {
		t.Fatal("未触发循环检测")
	}
	a.AnswerLoop("req-loop", false)
	if !collector.waitEnded(5 * time.Second) {
		t.Fatal("循环停止后流未结束")
	}
	var gotLoopErr bool
	for _, ev := range collector.events() {
		if ev.Kind == "error" && strings.Contains(ev.Error, "循环") {
			gotLoopErr = true
		}
	}
	if !gotLoopErr {
		t.Fatal("未收到循环停止错误事件")
	}
}

// 禁用工具流:DisabedTools 中的工具即使被模型调用也拒绝且不执行
func TestCascadeDisabledToolRejected(t *testing.T) {
	isolateAppData(t)
	rounds := [][]string{
		{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"write","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"x.txt\",\"content\":\"x\"}"}}]}}]}`,
		},
		{
			`{"choices":[{"delta":{"content":"ok"}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1}}`,
		},
	}
	srv := newAgentMock(t, rounds)
	a := newTestApp(t)
	conv := "conv-dis"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, func(c *Settings) { c.DisabledTools = []string{"write"} })
	collector := newEvCollector()
	a.emitHook = collector.hook()
	a.StartStream(StreamRequest{Prompt: "写", ConvId: conv, RequestId: "req-dis", Model: "mock-model"})
	// 文件未被写入
	ws := testWorkspacePath(conv)
	if _, err := os.Stat(filepath.Join(ws, "x.txt")); !os.IsNotExist(err) {
		t.Fatal("禁用工具仍执行了写入")
	}
	// 模型收到禁用提示
	var denied bool
	for _, ev := range collector.events() {
		if ev.Kind == "tool_result" && strings.Contains(ev.Error, "禁用") {
			denied = true
		}
	}
	if !denied {
		t.Fatal("未收到禁用提示")
	}
}

// 未知工具流:模型调用不存在的工具 → 报"未知工具"并继续
func TestCascadeUnknownTool(t *testing.T) {
	isolateAppData(t)
	rounds := [][]string{
		{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"no_such_tool","arguments":"{}"}}]}}]}`,
		},
		{
			`{"choices":[{"delta":{"content":"完成"}}]}`,
		},
	}
	srv := newAgentMock(t, rounds)
	a := newTestApp(t)
	conv := "conv-unk"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, nil)
	collector := newEvCollector()
	a.emitHook = collector.hook()
	a.StartStream(StreamRequest{Prompt: "调用", ConvId: conv, RequestId: "req-unk", Model: "mock-model"})
	var unknownErr, done bool
	for _, ev := range collector.events() {
		if ev.Kind == "tool_result" && strings.Contains(ev.Error, "未知工具") {
			unknownErr = true
		}
		if ev.Kind == "done" {
			done = true
		}
	}
	if !unknownErr || !done {
		t.Fatalf("unknown=%v done=%v events=%+v", unknownErr, done, collector.events())
	}
}

// 记忆流:agent 调用 memory(action=add) 写入 MEMORY.md → 注入 system prompt
func TestCascadeMemoryViaAgent(t *testing.T) {
	isolateAppData(t)
	rounds := [][]string{
		{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"memory","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"action\":\"add\",\"note\":\"记住:使用简体中文\",\"scope\":\"project\"}"}}]}}]}`,
		},
		{
			`{"choices":[{"delta":{"content":"已记住"}}]}`,
		},
	}
	srv := newAgentMock(t, rounds)
	a := newTestApp(t)
	conv := "conv-mem"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, nil)
	collector := newEvCollector()
	a.emitHook = collector.hook()
	a.StartStream(StreamRequest{Prompt: "记住偏好", ConvId: conv, RequestId: "req-mem", Model: "mock-model"})
	if !collector.waitEnded(5 * time.Second) {
		t.Fatal("流未结束")
	}
	ws := testWorkspacePath(conv)
	data, err := os.ReadFile(filepath.Join(ws, memoryFile))
	if err != nil || !strings.Contains(string(data), "使用简体中文") {
		t.Fatalf("MEMORY.md = %q err=%v", string(data), err)
	}
	sys := buildAgentSystem(a.loadSettings(), ws)
	if !strings.Contains(sys, "使用简体中文") {
		t.Fatal("记忆未注入 system prompt")
	}
}

// run_command 危险模式识别:yolo 模式下高危命令仍需弹窗确认;确认后执行成功
func TestCascadeRunCommandAlwaysAskInYolo(t *testing.T) {
	isolateAppData(t)
	rounds := [][]string{
		{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"run_command","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"command\":\"echo hi & del /q temp.txt\",\"purpose\":\"测试\",\"impact\":\"无\",\"timeout\":5}"}}]}}]}`,
		},
		{
			`{"choices":[{"delta":{"content":"执行完毕"}}]}`,
		},
	}
	srv := newAgentMock(t, rounds)
	a := newTestApp(t)
	conv := "conv-cmd"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, func(c *Settings) { c.PermissionMode = "yolo" })
	collector := newEvCollector()
	a.emitHook = collector.hook()
	go a.StartStream(StreamRequest{Prompt: "执行命令", ConvId: conv, RequestId: "req-cmd", Model: "mock-model"})
	// 命令含高危段(del)→ yolo 下仍弹窗确认
	ask := collector.waitKind("tool_ask", 5*time.Second)
	if ask == nil {
		t.Fatal("yolo 下高危命令未弹窗确认")
	}
	a.AnswerToolAsk(ask.CallId, true)
	if !collector.waitEnded(5 * time.Second) {
		t.Fatal("流未结束")
	}
	var got string
	for _, ev := range collector.events() {
		if ev.Kind == "tool_result" && ev.Tool == "run_command" {
			got = ev.Result
		}
	}
	if !strings.Contains(got, "hi") {
		t.Fatalf("run_command 结果 = %q", got)
	}
}

// run_command 危险模式识别:yolo 模式下低危命令直接执行,不弹窗
func TestCascadeRunCommandYoloLowRiskAutoRuns(t *testing.T) {
	isolateAppData(t)
	rounds := [][]string{
		{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"run_command","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"command\":\"echo hi\",\"purpose\":\"测试\",\"impact\":\"无\",\"timeout\":5}"}}]}}]}`,
		},
		{
			`{"choices":[{"delta":{"content":"执行完毕"}}]}`,
		},
	}
	srv := newAgentMock(t, rounds)
	a := newTestApp(t)
	conv := "conv-cmd-low"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, func(c *Settings) { c.PermissionMode = "yolo" })
	collector := newEvCollector()
	a.emitHook = collector.hook()
	go a.StartStream(StreamRequest{Prompt: "执行命令", ConvId: conv, RequestId: "req-cmd-low", Model: "mock-model"})
	// 低危命令(echo hi)→ 不应弹窗,直接执行
	if ask := collector.waitKind("tool_ask", 800*time.Millisecond); ask != nil {
		t.Fatal("yolo 下低危命令不应弹窗确认")
	}
	if !collector.waitEnded(5 * time.Second) {
		t.Fatal("流未结束")
	}
	var got string
	for _, ev := range collector.events() {
		if ev.Kind == "tool_result" && ev.Tool == "run_command" {
			got = ev.Result
		}
	}
	if !strings.Contains(got, "hi") {
		t.Fatalf("run_command 结果 = %q", got)
	}
}

// skill 全流程:默认目录扫描 → ListSkills → system prompt 索引 → use_skill 加载正文
func TestCascadeSkillIndexAndUse(t *testing.T) {
	isolateAppData(t)
	dir := defaultSkillDir()
	p := filepath.Join(dir, "webx", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("---\nname: webx\ndescription: 联网调研\n---\n正文:搜索并总结"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(t)
	skills := a.ListSkills()
	if len(skills) != 1 || skills[0].Name != "webx" || skills[0].Description != "联网调研" {
		t.Fatalf("ListSkills = %+v", skills)
	}
	ws := t.TempDir()
	sys := buildAgentSystem(defaultSettings(), ws)
	if !strings.Contains(sys, "webx") || !strings.Contains(sys, "联网调研") {
		t.Fatalf("system prompt 索引缺失: %s", sys)
	}
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	ctx = context.WithValue(ctx, agentCtxKey("app"), a)
	tool := findBuiltinTool("use_skill")
	res, err := tool.Handler(ctx, json.RawMessage(`{"skill":"webx"}`))
	if err != nil || !strings.Contains(res, "搜索并总结") {
		t.Fatalf("use_skill = %q err=%v", res, err)
	}
}

// 请求体级联:History 中 system/空白消息被过滤,user/assistant 保留,
// system prompt(含工作区记忆)以 system 角色前缀注入
func TestCascadeHistoryFilteredAndSystemPrefixed(t *testing.T) {
	isolateAppData(t)
	var mu sync.Mutex
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		lastBody = body
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"ok"}}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	a := newTestApp(t)
	conv := "conv-hf"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, nil)
	collector := newEvCollector()
	a.emitHook = collector.hook()
	a.StartStream(StreamRequest{
		Prompt: "最后提问",
		History: []ChatMsg{
			{Role: "user", Content: "你好"},
			{Role: "assistant", Content: "在的"},
			{Role: "system", Content: "应被过滤"},
			{Role: "user", Content: "   "},
		},
		ConvId:    conv,
		RequestId: "req-hf",
		Model:     "mock-model",
	})
	if !collector.waitEnded(5 * time.Second) {
		t.Fatal("流未结束")
	}
	mu.Lock()
	msgs, _ := lastBody["messages"].([]any)
	mu.Unlock()
	if len(msgs) != 4 {
		t.Fatalf("messages 条数 = %d: %v", len(msgs), msgs)
	}
	var roles []string
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		roles = append(roles, fmt.Sprintf("%v", mm["role"]))
	}
	if strings.Join(roles, ",") != "system,user,assistant,user" {
		t.Fatalf("roles = %v", roles)
	}
	if last := msgs[3].(map[string]any)["content"]; last != "最后提问" {
		t.Fatalf("最后消息 = %v", last)
	}
}

// 停止流:StartStream 后 StopStream → runAgent 退出且不发 done
func TestStopStreamCancelsAgent(t *testing.T) {
	isolateAppData(t)
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"part1"}}]}`+"\n\n")
		fl.Flush()
		close(started)
		<-r.Context().Done() // 等待客户端取消
	}))
	defer srv.Close()
	a := newTestApp(t)
	conv := "conv-stop"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, nil)
	var mu sync.Mutex
	var gotChunk, gotDone bool
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "text_delta" {
			gotChunk = true
		}
		if ev.Kind == "done" || ev.Kind == "error" {
			gotDone = true
		}
	}
	go a.StartStream(StreamRequest{Prompt: "hi", ConvId: conv, RequestId: "req-stop", Model: "mock-model"})
	<-started
	time.Sleep(100 * time.Millisecond)
	a.StopStream("req-stop")
	// 等 runAgent 退出(engine streams 表清理)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if !a.engine.Active("req-stop") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("停止后流仍在运行")
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if !gotChunk {
		t.Fatal("应收到首个 chunk")
	}
	if gotDone {
		t.Fatal("取消后不应收到 done/error")
	}
}
