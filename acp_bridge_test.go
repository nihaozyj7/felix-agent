package main

/* ================= ACP 宿主桥测试 =================
 *
 * 覆盖:--acp 入口判定、一轮 prompt 的完整链路(session/new → prompt → 通知 → stopReason)、
 * 多轮历史回传、工具授权走 request_permission(客户端不支持时拒绝)、工作区登记、表单降级。
 * 客户端一侧用内存管道手写协议帧,和真实编辑器走同一条代码路径。
 */

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"felix/acp"
)

/* ---------------- 假客户端 ---------------- */

type acpTestClient struct {
	t *testing.T
	w *io.PipeWriter
	r *bufio.Reader
}

func newACPTestClient(t *testing.T, agent acp.Agent) *acpTestClient {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = acp.Serve(ctx, c2sR, s2cW, agent, acp.Implementation{Name: "felix", Version: "test"})
	}()
	c := &acpTestClient{t: t, w: c2sW, r: bufio.NewReader(s2cR)}
	t.Cleanup(func() {
		cancel()
		_ = c2sW.Close()
		<-done
		_ = s2cW.Close()
	})
	return c
}

func (c *acpTestClient) send(v any) {
	c.t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		c.t.Fatalf("序列化失败: %v", err)
	}
	if _, err := c.w.Write(append(data, '\n')); err != nil {
		c.t.Fatalf("写帧失败: %v", err)
	}
}

func (c *acpTestClient) readFrame() map[string]json.RawMessage {
	c.t.Helper()
	type res struct {
		line []byte
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		line, err := c.r.ReadBytes('\n')
		ch <- res{line, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil && len(r.line) == 0 {
			c.t.Fatalf("读帧失败: %v", r.err)
		}
		var f map[string]json.RawMessage
		if err := json.Unmarshal(r.line, &f); err != nil {
			c.t.Fatalf("帧不是合法 JSON: %v (%s)", err, r.line)
		}
		return f
	case <-time.After(20 * time.Second):
		c.t.Fatal("等待服务端响应超时")
		return nil
	}
}

// call 发请求并等响应,途中收到的通知全部返回。
func (c *acpTestClient) call(id int, method string, params any) (map[string]json.RawMessage, []map[string]json.RawMessage) {
	c.t.Helper()
	c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	want := json.RawMessage(jsonInt(id))
	var notices []map[string]json.RawMessage
	for {
		f := c.readFrame()
		if raw, ok := f["id"]; ok && string(raw) == string(want) {
			return f, notices
		}
		notices = append(notices, f)
	}
}

// prompt 发一轮 session/prompt;onPerm 处理工具授权请求(为 nil 时一律选 allow-once)。
func (c *acpTestClient) prompt(sessionID, text string, onPerm func(params json.RawMessage) any) (string, []map[string]json.RawMessage) {
	c.t.Helper()
	c.send(map[string]any{"jsonrpc": "2.0", "id": 500, "method": "session/prompt", "params": map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": text}},
	}})
	var notices []map[string]json.RawMessage
	for {
		f := c.readFrame()
		if raw, ok := f["id"]; ok && string(raw) == "500" {
			var res acp.PromptResult
			_ = json.Unmarshal(f["result"], &res)
			return res.StopReason, notices
		}
		if string(f["method"]) == `"session/request_permission"` {
			var respond any
			if onPerm != nil {
				respond = onPerm(f["params"])
			} else {
				respond = map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow-once"}}
			}
			if respond != nil {
				c.send(map[string]any{"jsonrpc": "2.0", "id": f["id"], "result": respond})
			} else {
				c.send(map[string]any{"jsonrpc": "2.0", "id": f["id"],
					"error": map[string]any{"code": acp.CodeMethodNotFound, "message": "不支持的请求"}})
			}
			continue
		}
		notices = append(notices, f)
	}
}

func jsonInt(v int) []byte {
	b, _ := json.Marshal(v)
	return b
}

// updateKinds 从通知里提取 sessionUpdate 种类序列。
func updateKinds(notices []map[string]json.RawMessage) []string {
	var out []string
	for _, n := range notices {
		var p struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
			} `json:"update"`
		}
		if err := json.Unmarshal(n["params"], &p); err == nil && p.Update.SessionUpdate != "" {
			out = append(out, p.Update.SessionUpdate)
		}
	}
	return out
}

func joinedUpdates(notices []map[string]json.RawMessage, kind string) string {
	var sb strings.Builder
	for _, n := range notices {
		var p struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
				Content       struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"update"`
		}
		if err := json.Unmarshal(n["params"], &p); err == nil && p.Update.SessionUpdate == kind {
			sb.WriteString(p.Update.Content.Text)
		}
	}
	return sb.String()
}

/* ---------------- App 装配 ---------------- */

// newACPTestHost 构造「ACP 模式下的 App + 宿主桥」:与 runACPAgent 相同的接线,只是
// 模型指向假 OpenAI 服务。
func newACPTestHost(t *testing.T, srvURL string, mutate func(*Settings)) (*acpHost, *App) {
	t.Helper()
	isolateAppData(t)
	a := newTestApp(t)
	writeAppConfig(t, a, srvURL, mutate)
	host := newACPHost(a)
	a.acpHooks = host
	a.emitHook = host.dispatch
	t.Cleanup(func() {
		a.emitHook = nil
		a.acpHooks = nil
	})
	return host, a
}

/* ---------------- 用例 ---------------- */

// --acp 出现在任意位置即进入 ACP 模式(其它参数照旧忽略)。
func TestACPModeRequested(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"--acp"}, true},
		{[]string{"--acp", "--verbose"}, true},
		{[]string{"-x"}, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := acpModeRequested(c.args); got != c.want {
			t.Errorf("acpModeRequested(%v) = %v, want %v", c.args, got, c.want)
		}
	}
}

// 一轮对话:session/new 登记工作区;prompt 把正文增量翻成 agent_message_chunk;
// stopReason=end_turn;第二轮请求带上第一轮的历史。
func TestACPPromptEndToEnd(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		n := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		text := "第一轮回答"
		if n > 1 {
			text = "第二轮回答"
		}
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", text)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	host, _ := newACPTestHost(t, srv.URL, nil)
	_ = host
	client := newACPTestClient(t, host)

	// 工作目录用一个真实存在的临时目录(客户端打开的项目)
	project := t.TempDir()
	resp, _ := client.call(1, "session/new", map[string]any{"cwd": project})
	if resp["error"] != nil {
		t.Fatalf("session/new 返回错误: %s", resp["error"])
	}
	var nr acp.NewSessionResult
	_ = json.Unmarshal(resp["result"], &nr)
	if nr.SessionID == "" {
		t.Fatal("session/new 未返回 sessionId")
	}
	// 会话工作区 = 客户端给的 cwd
	if got := testWorkspacePath(nr.SessionID); got != project {
		t.Errorf("工作区登记 = %q, want %q", got, project)
	}

	stop, notices := client.prompt(nr.SessionID, "第一轮问题", nil)
	if stop != acp.StopEndTurn {
		t.Errorf("stopReason = %q, want end_turn", stop)
	}
	if got := joinedUpdates(notices, acp.UpdateAgentMessage); !strings.Contains(got, "第一轮回答") {
		t.Errorf("正文通知 = %q, 缺少回答内容", got)
	}

	stop, _ = client.prompt(nr.SessionID, "第二轮问题", nil)
	if stop != acp.StopEndTurn {
		t.Errorf("第二轮 stopReason = %q", stop)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) < 2 {
		t.Fatalf("模型调用次数 = %d, want >= 2", len(bodies))
	}
	if !strings.Contains(bodies[1], "第一轮问题") || !strings.Contains(bodies[1], "第一轮回答") {
		t.Errorf("第二轮请求未带上一轮历史: %s", bodies[1])
	}
}

// 工具授权:ask 模式下写工具触发 session/request_permission;客户端选 allow-once 后文件真的写出来。
func TestACPToolPermissionAllow(t *testing.T) {
	srv := newAgentMock(t, [][]string{
		{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"write","arguments":"{\"path\":\"out.txt\",\"content\":\"hello\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		{
			`{"choices":[{"delta":{"content":"写好了"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		},
	})

	host, _ := newACPTestHost(t, srv.URL, func(c *Settings) { c.PermissionMode = "ask" })
	client := newACPTestClient(t, host)
	project := t.TempDir()
	resp, _ := client.call(1, "session/new", map[string]any{"cwd": project})
	var nr acp.NewSessionResult
	_ = json.Unmarshal(resp["result"], &nr)

	permSeen := 0
	stop, notices := client.prompt(nr.SessionID, "写个文件", func(params json.RawMessage) any {
		permSeen++
		var p acp.RequestPermissionParams
		if err := json.Unmarshal(params, &p); err != nil {
			t.Errorf("解析授权参数失败: %v", err)
		}
		if p.SessionID != nr.SessionID {
			t.Errorf("授权 sessionId = %q, want %q", p.SessionID, nr.SessionID)
		}
		if len(p.Options) == 0 || p.Options[0].OptionID != "allow-once" {
			t.Errorf("授权选项不符: %+v", p.Options)
		}
		if p.ToolCall.Name != "write" {
			t.Errorf("授权工具名 = %q, want write", p.ToolCall.Name)
		}
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow-once"}}
	})
	if stop != acp.StopEndTurn {
		t.Errorf("stopReason = %q", stop)
	}
	if permSeen != 1 {
		t.Errorf("授权请求次数 = %d, want 1", permSeen)
	}
	if _, err := os.Stat(filepath.Join(project, "out.txt")); err != nil {
		t.Errorf("工具未在工作区写出文件: %v", err)
	}
	kinds := strings.Join(updateKinds(notices), ",")
	if !strings.Contains(kinds, acp.UpdateToolCall) || !strings.Contains(kinds, acp.UpdateToolCallUpdate) {
		t.Errorf("缺少工具调用通知, got: %s", kinds)
	}
}

// 客户端不接受授权请求(-32601)→ 拒绝执行。
func TestACPToolPermissionUnsupportedDenies(t *testing.T) {
	srv := newAgentMock(t, [][]string{
		{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"write","arguments":"{\"path\":\"out.txt\",\"content\":\"hi\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		{
			`{"choices":[{"delta":{"content":"完成"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		},
	})

	host, _ := newACPTestHost(t, srv.URL, func(c *Settings) { c.PermissionMode = "ask" })
	client := newACPTestClient(t, host)
	project := t.TempDir()
	resp, _ := client.call(1, "session/new", map[string]any{"cwd": project})
	var nr acp.NewSessionResult
	_ = json.Unmarshal(resp["result"], &nr)

	stop, _ := client.prompt(nr.SessionID, "写个文件", func(json.RawMessage) any { return nil })
	if stop != acp.StopEndTurn {
		t.Errorf("stopReason = %q", stop)
	}
	if _, err := os.Stat(filepath.Join(project, "out.txt")); !os.IsNotExist(err) {
		t.Errorf("客户端不支持授权时不应写文件: %v", err)
	}
}

// allow_always:同一会话内再次调用同名工具不再询问。
func TestACPToolPermissionAllowAlways(t *testing.T) {
	srv := newAgentMock(t, [][]string{
		{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"write","arguments":"{\"path\":\"a.txt\",\"content\":\"1\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_2","type":"function","function":{"name":"write","arguments":"{\"path\":\"b.txt\",\"content\":\"2\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		},
		{
			`{"choices":[{"delta":{"content":"都写好了"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		},
	})

	host, _ := newACPTestHost(t, srv.URL, func(c *Settings) { c.PermissionMode = "ask" })
	client := newACPTestClient(t, host)
	project := t.TempDir()
	resp, _ := client.call(1, "session/new", map[string]any{"cwd": project})
	var nr acp.NewSessionResult
	_ = json.Unmarshal(resp["result"], &nr)

	asked := 0
	_, _ = client.prompt(nr.SessionID, "写两个文件", func(json.RawMessage) any {
		asked++
		return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow-always"}}
	})
	if asked != 1 {
		t.Errorf("授权询问次数 = %d, want 1(第二次应被 allow_always 放行)", asked)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(project, name)); err != nil {
			t.Errorf("%s 未写出: %v", name, err)
		}
	}
}

// 非法 cwd:session/new 回错误,不会建出会话。
func TestACPNewSessionRequiresExistingCwd(t *testing.T) {
	host, _ := newACPTestHost(t, "http://127.0.0.1:1", nil)
	client := newACPTestClient(t, host)
	resp, _ := client.call(1, "session/new", map[string]any{"cwd": filepath.Join(t.TempDir(), "不存在")})
	if resp["error"] == nil {
		t.Fatal("cwd 不存在时 session/new 应返回错误")
	}
	if len(host.sessions) != 0 {
		t.Errorf("不应创建会话, got %d", len(host.sessions))
	}
}

// 无窗口环境没有表单 UI:ask_user 直接得到「不支持表单」的说明,引擎不会卡住。
func TestACPAskFormFallback(t *testing.T) {
	host, _ := newACPTestHost(t, "http://127.0.0.1:1", nil)
	got, err := host.askForm(context.Background(), "c1", "r1", "call1", `{}`)
	if err != nil {
		t.Fatalf("askForm 返回错误: %v", err)
	}
	if !strings.Contains(got, "不支持表单") {
		t.Errorf("askForm 说明 = %q", got)
	}
	// 循环检测在无窗口环境下不再问人:直接结束本轮
	if host.askLoop(context.Background(), StreamRequest{}, "重复调用") {
		t.Error("askLoop 应返回 false(结束本轮)")
	}
}

// 流式重试失败尝试的正文被 rollback 后,不得进入 ACP 会话历史(下一轮上下文)。
func TestACPRollbackRemovesFailedAttemptText(t *testing.T) {
	h := &acpHost{}
	s := &acpSession{}
	for _, ev := range []StreamEvent{
		{Kind: "text_begin", SegId: "text-0"},
		{Kind: "text_delta", SegId: "text-0", Delta: "失败半截正文"},
		{Kind: "rollback", SegIds: []string{"text-0"}},
		{Kind: "text_begin", SegId: "text-0-r1"},
		{Kind: "text_delta", SegId: "text-0-r1", Delta: "成功正文"},
	} {
		if _, term := h.handleEvent(s, nil, ev); term {
			t.Fatalf("非终态事件提前结束: %s", ev.Kind)
		}
	}
	s.mu.Lock()
	got := s.assistantTextLocked()
	s.mu.Unlock()
	if got != "成功正文" {
		t.Fatalf("回滚后正文 = %q, want 成功正文", got)
	}
}

func TestACPBackpressureKeepsTerminal(t *testing.T) {
	h := newACPHost(nil)
	h.addSink("r")
	defer h.removeSink("r")
	ch := h.sinkFor("r").events
	for i := 0; i < cap(ch); i++ {
		h.dispatch(StreamEvent{RequestId: "r", Kind: "text_delta"})
	}
	done := make(chan struct{})
	go func() { defer close(done); h.dispatch(StreamEvent{RequestId: "r", Kind: "done"}) }()
	for i := 0; i < cap(ch); i++ {
		<-ch
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("终态发送阻塞")
	}
	select {
	case ev := <-ch:
		if ev.Kind != "done" {
			t.Fatal(ev.Kind)
		}
	default:
		t.Fatal("丢失终态")
	}
}

func TestACPForcedPermissionIgnoresToolGrant(t *testing.T) {
	h := newACPHost(nil)
	h.sessions["s"] = &acpSession{allow: map[string]bool{"write": true}}
	for _, reason := range []string{"outside", "always"} {
		if h.askTool(context.Background(), StreamEvent{ConvId: "s", PermissionReason: reason}, "write", "{}") {
			t.Fatal(reason)
		}
	}
}
