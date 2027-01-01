package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

/* ================= 协议层测试(内存管道 + 假 Agent 扮演客户端与 agent) =================
 *
 * 用两对 io.Pipe 拼出一条双向连接:测试代码在「客户端」一侧写请求帧、读通知帧,
 * Serve 在另一侧跑真实的协议实现。这样验证的是真实分帧与分发路径,
 * 不依赖 Wails、不使用任何网络端口。
 */

type harness struct {
	t   *testing.T
	cw  *io.PipeWriter // 客户端 → 服务端
	cr  *bufio.Reader  // 服务端 → 客户端
	ctx context.Context
}

func newHarness(t *testing.T, agent Agent) *harness {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = Serve(ctx, c2sR, s2cW, agent, Implementation{Name: "felix", Title: "Felix", Version: "test"})
	}()
	h := &harness{t: t, cw: c2sW, cr: bufio.NewReader(s2cR), ctx: ctx}
	t.Cleanup(func() {
		cancel()
		_ = c2sW.Close()
		_ = c2sW.CloseWithError(io.EOF)
		<-done
		_ = s2cW.Close()
	})
	return h
}

// send 写一帧出去。
func (h *harness) send(v any) {
	h.t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		h.t.Fatalf("序列化帧失败: %v", err)
	}
	if _, err := h.cw.Write(append(data, '\n')); err != nil {
		h.t.Fatalf("写帧失败: %v", err)
	}
}

// readFrame 读一帧(带超时保护,避免测试卡死)。
func (h *harness) readFrame() map[string]json.RawMessage {
	h.t.Helper()
	type result struct {
		line []byte
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := h.cr.ReadBytes('\n')
		ch <- result{line, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil && len(r.line) == 0 {
			h.t.Fatalf("读帧失败: %v", r.err)
		}
		var f map[string]json.RawMessage
		if err := json.Unmarshal(r.line, &f); err != nil {
			h.t.Fatalf("帧不是合法 JSON: %v (%s)", err, r.line)
		}
		return f
	case <-time.After(5 * time.Second):
		h.t.Fatal("等待服务端响应超时")
		return nil
	}
}

// call 发一个请求并返回响应帧,同时收集途中收到的通知帧。
func (h *harness) call(id any, method string, params any) (resp map[string]json.RawMessage, notices []map[string]json.RawMessage) {
	h.t.Helper()
	h.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	wantID, _ := json.Marshal(id)
	for {
		f := h.readFrame()
		if raw, ok := f["id"]; ok && string(raw) == string(wantID) {
			return f, notices
		}
		notices = append(notices, f)
	}
}

/* ---------------- 假 Agent ---------------- */

type fakeAgent struct {
	mu       sync.Mutex
	newCalls []NewSessionParams
	prompts  []PromptRequest
	cancelCh chan string
	onPrompt func(ctx context.Context, req PromptRequest, c Client) (string, error)
	// models 为空表示「不提供模型选择」:session/new 的响应里就不带 models
	models   []string
	current  string
	setCalls []SetModelParams
}

// Models 实现 Agent。
func (f *fakeAgent) Models(_ context.Context, _ string) (SessionModels, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := SessionModels{CurrentModelID: f.current}
	for _, m := range f.models {
		out.AvailableModels = append(out.AvailableModels, ModelInfo{ModelID: m, Name: m})
	}
	return out, nil
}

// SetModel 实现 Agent。
func (f *fakeAgent) SetModel(_ context.Context, sessionID, modelID string) (SessionModels, error) {
	f.mu.Lock()
	ok := false
	for _, m := range f.models {
		if m == modelID {
			ok = true
		}
	}
	if ok {
		f.current = modelID
		f.setCalls = append(f.setCalls, SetModelParams{SessionID: sessionID, ModelID: modelID})
	}
	f.mu.Unlock()
	if !ok {
		return SessionModels{}, &RPCError{Code: CodeInvalidParams, Message: "没有这个模型"}
	}
	return f.Models(context.Background(), sessionID)
}

func (f *fakeAgent) NewSession(_ context.Context, p NewSessionParams) (string, error) {
	f.mu.Lock()
	f.newCalls = append(f.newCalls, p)
	f.mu.Unlock()
	return "sess-1", nil
}

func (f *fakeAgent) Prompt(ctx context.Context, req PromptRequest, c Client) (string, error) {
	f.mu.Lock()
	f.prompts = append(f.prompts, req)
	hook := f.onPrompt
	f.mu.Unlock()
	if hook != nil {
		return hook(ctx, req, c)
	}
	return StopEndTurn, nil
}

func (f *fakeAgent) Cancel(sessionID string) {
	f.mu.Lock()
	ch := f.cancelCh
	f.mu.Unlock()
	if ch != nil {
		select {
		case ch <- sessionID:
		default:
		}
	}
}

func (f *fakeAgent) lastPrompt() PromptRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prompts) == 0 {
		return PromptRequest{}
	}
	return f.prompts[len(f.prompts)-1]
}

/* ---------------- 用例 ---------------- */

// initialize 必须回协议版本、能力声明(接受内联图片与内嵌文本资源、不接受音频)与身份信息。
func TestInitializeCapabilities(t *testing.T) {
	h := newHarness(t, &fakeAgent{})
	resp, _ := h.call(0, "initialize", map[string]any{"protocolVersion": 1})

	if resp["error"] != nil {
		t.Fatalf("initialize 返回错误: %s", resp["error"])
	}
	var res InitializeResult
	if err := json.Unmarshal(resp["result"], &res); err != nil {
		t.Fatalf("解析 initialize 结果失败: %v", err)
	}
	if res.ProtocolVersion != 1 {
		t.Errorf("protocolVersion = %d, want 1", res.ProtocolVersion)
	}
	if res.AgentInfo.Name != "felix" {
		t.Errorf("agentInfo.name = %q, want felix", res.AgentInfo.Name)
	}
	if res.AgentCapabilities.LoadSession {
		t.Error("loadSession 不应为 true(本实现不支持 session/load)")
	}
	pc := res.AgentCapabilities.PromptCapabilities
	if !pc.Image || !pc.EmbeddedContext || pc.Audio {
		t.Errorf("promptCapabilities 应支持 image+embeddedContext、不支持 audio, got %+v", pc)
	}
	// 客户端下发 MCP server 的能力已实现:两种远程传输都要声明,否则客户端不会下发
	if !res.AgentCapabilities.MCPCapabilities.HTTP || !res.AgentCapabilities.MCPCapabilities.SSE {
		t.Errorf("mcpCapabilities 应声明 http 与 sse, got %+v", res.AgentCapabilities.MCPCapabilities)
	}
}

// session/new 把 cwd 传给 agent;session/prompt 期间 agent 的 Update 会变成 session/update 通知,
// 且响应带 stopReason。
func TestSessionNewAndPromptUpdates(t *testing.T) {
	agent := &fakeAgent{}
	agent.onPrompt = func(_ context.Context, _ PromptRequest, c Client) (string, error) {
		if err := c.Update("sess-1", MessageChunk{
			SessionUpdate: UpdateAgentMessage,
			Content:       TextContent{Type: "text", Text: "你好"},
		}); err != nil {
			return "", err
		}
		return StopEndTurn, nil
	}
	h := newHarness(t, agent)

	resp, _ := h.call(1, "session/new", map[string]any{"cwd": `C:\work\proj`})
	if resp["error"] != nil {
		t.Fatalf("session/new 返回错误: %s", resp["error"])
	}
	var nr NewSessionResult
	_ = json.Unmarshal(resp["result"], &nr)
	if nr.SessionID != "sess-1" {
		t.Errorf("sessionId = %q, want sess-1", nr.SessionID)
	}
	if got := agent.newCalls[0].Cwd; got != `C:\work\proj` {
		t.Errorf("agent 收到的 cwd = %q", got)
	}

	resp, notices := h.call(2, "session/prompt", map[string]any{
		"sessionId": "sess-1",
		"prompt":    []map[string]any{{"type": "text", "text": "读一下 main.go"}},
	})
	if resp["error"] != nil {
		t.Fatalf("session/prompt 返回错误: %s", resp["error"])
	}
	var pr PromptResult
	_ = json.Unmarshal(resp["result"], &pr)
	if pr.StopReason != StopEndTurn {
		t.Errorf("stopReason = %q, want end_turn", pr.StopReason)
	}

	if len(notices) != 1 {
		t.Fatalf("应收到 1 条通知, got %d: %v", len(notices), notices)
	}
	notice := notices[0]
	if string(notice["method"]) != `"session/update"` {
		t.Errorf("通知方法 = %s, want session/update", notice["method"])
	}
	var params struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if err := json.Unmarshal(notice["params"], &params); err != nil {
		t.Fatalf("解析通知参数失败: %v", err)
	}
	if params.SessionID != "sess-1" {
		t.Errorf("通知 sessionId = %q", params.SessionID)
	}
	var chunk struct {
		SessionUpdate string `json:"sessionUpdate"`
		Content       struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(params.Update, &chunk); err != nil {
		t.Fatalf("解析 update 失败: %v", err)
	}
	if chunk.SessionUpdate != UpdateAgentMessage || chunk.Content.Text != "你好" {
		t.Errorf("update 内容不符: %s", params.Update)
	}

	if got := agent.lastPrompt(); got.Text != "读一下 main.go" || got.SessionID != "sess-1" {
		t.Errorf("agent 收到的PromptRequest = %+v", got)
	}
}

// resource_link 要被还原成本地路径交给 agent,不混进正文。
func TestPromptResourceLinkToPath(t *testing.T) {
	agent := &fakeAgent{}
	h := newHarness(t, agent)
	h.call(1, "initialize", map[string]any{"protocolVersion": 1})
	h.call(2, "session/new", map[string]any{"cwd": `C:\work`})
	h.call(3, "session/prompt", map[string]any{
		"sessionId": "sess-1",
		"prompt": []map[string]any{
			{"type": "text", "text": "看看这个文件"},
			{"type": "resource_link", "uri": "file:///C:/work/main.go", "name": "main.go"},
		},
	})
	got := agent.lastPrompt()
	if got.Text != "看看这个文件" {
		t.Errorf("正文 = %q", got.Text)
	}
	if len(got.Files) != 1 || got.Files[0] != `C:/work/main.go` {
		t.Errorf("files = %v, want [C:/work/main.go]", got.Files)
	}
}

// session/cancel 通知要把取消转给 agent,且本轮响应为 cancelled。
func TestPromptCancel(t *testing.T) {
	agent := &fakeAgent{cancelCh: make(chan string, 1)}
	agent.onPrompt = func(_ context.Context, _ PromptRequest, _ Client) (string, error) {
		<-agent.cancelCh // 等客户端取消
		return StopCancelled, nil
	}
	h := newHarness(t, agent)
	h.call(1, "initialize", map[string]any{"protocolVersion": 1})
	h.call(2, "session/new", map[string]any{"cwd": `C:\work`})

	// 取消是通知(无 id):先发 prompt 请求,再发 cancel,最后读回响应
	h.send(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/prompt",
		"params": map[string]any{"sessionId": "sess-1", "prompt": []map[string]any{{"type": "text", "text": "hi"}}}})
	h.send(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": "sess-1"}})

	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("等待 prompt 响应超时")
		default:
		}
		f := h.readFrame()
		if raw, ok := f["id"]; ok && string(raw) == "3" {
			var pr PromptResult
			_ = json.Unmarshal(f["result"], &pr)
			if pr.StopReason != StopCancelled {
				t.Errorf("stopReason = %q, want cancelled", pr.StopReason)
			}
			return
		}
	}
}

// 未实现的方法必须回 -32601(客户端据此判断能力)。
func TestUnknownMethodReturnsMethodNotFound(t *testing.T) {
	h := newHarness(t, &fakeAgent{})
	resp, _ := h.call(9, "session/load", map[string]any{"sessionId": "x"})
	var rpcErr RPCError
	if err := json.Unmarshal(resp["error"], &rpcErr); err != nil {
		t.Fatalf("应返回 JSON-RPC 错误, got: %v", resp)
	}
	if rpcErr.Code != CodeMethodNotFound {
		t.Errorf("错误码 = %d, want %d", rpcErr.Code, CodeMethodNotFound)
	}
}

// agent 发 request_permission → 客户端选 allow-once → agent 拿到 optionId。
func TestRequestPermissionSelected(t *testing.T) {
	agent := &fakeAgent{}
	gotOption := make(chan string, 1)
	agent.onPrompt = func(ctx context.Context, _ PromptRequest, c Client) (string, error) {
		opt, err := c.RequestPermission(ctx, RequestPermissionParams{
			SessionID: "sess-1",
			ToolCall:  ToolCallUpdate{SessionUpdate: UpdateToolCall, ToolCallID: "call-1", Title: "写文件"},
			Options: []PermissionOption{
				{OptionID: "allow-once", Name: "允许一次", Kind: PermAllowOnce},
				{OptionID: "reject-once", Name: "拒绝", Kind: PermRejectOnce},
			},
		})
		if err != nil {
			return "", err
		}
		gotOption <- opt
		return StopEndTurn, nil
	}
	h := newHarness(t, agent)
	h.call(1, "initialize", map[string]any{"protocolVersion": 1})
	h.call(2, "session/new", map[string]any{"cwd": `C:\work`})

	// prompt 请求会阻塞在 permission 上:手动发请求,读到来的是 permission 请求帧,再回包
	h.send(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/prompt",
		"params": map[string]any{"sessionId": "sess-1", "prompt": []map[string]any{{"type": "text", "text": "写个文件"}}}})

	var permFrame map[string]json.RawMessage
	for {
		f := h.readFrame()
		if string(f["method"]) == `"session/request_permission"` {
			permFrame = f
			break
		}
	}
	var permReq RequestPermissionParams
	if err := json.Unmarshal(permFrame["params"], &permReq); err != nil {
		t.Fatalf("解析 permission 参数失败: %v", err)
	}
	if permReq.SessionID != "sess-1" || permReq.ToolCall.ToolCallID != "call-1" || len(permReq.Options) != 2 {
		t.Errorf("permission 参数不符: %+v", permReq)
	}
	// 回「选中 allow-once」
	h.send(map[string]any{"jsonrpc": "2.0", "id": permFrame["id"],
		"result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow-once"}}})

	for {
		f := h.readFrame()
		if raw, ok := f["id"]; ok && string(raw) == "3" {
			break
		}
	}
	select {
	case opt := <-gotOption:
		if opt != "allow-once" {
			t.Errorf("agent 拿到的 optionId = %q", opt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agent 未收到 permission 结果")
	}
}

// 客户端不支持 request_permission(回 -32601)→ 调用方可以识别并降级(放行)。
func TestRequestPermissionUnsupported(t *testing.T) {
	agent := &fakeAgent{}
	errCh := make(chan error, 1)
	agent.onPrompt = func(ctx context.Context, _ PromptRequest, c Client) (string, error) {
		_, err := c.RequestPermission(ctx, RequestPermissionParams{SessionID: "sess-1"})
		errCh <- err
		return StopEndTurn, nil
	}
	h := newHarness(t, agent)
	h.call(1, "initialize", map[string]any{"protocolVersion": 1})
	h.call(2, "session/new", map[string]any{"cwd": `C:\work`})
	h.send(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/prompt",
		"params": map[string]any{"sessionId": "sess-1", "prompt": []map[string]any{{"type": "text", "text": "x"}}}})

	for {
		f := h.readFrame()
		if string(f["method"]) == `"session/request_permission"` {
			h.send(map[string]any{"jsonrpc": "2.0", "id": f["id"],
				"error": map[string]any{"code": CodeMethodNotFound, "message": "method not found"}})
			break
		}
	}
	select {
	case err := <-errCh:
		if !IsMethodNotFound(err) {
			t.Errorf("err = %v, want 方法未实现", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agent 未收到 permission 错误")
	}
}

// fileURIToPath:资源 URI 还原成本地路径(Windows 去掉 URI 的一级斜杠)。
func TestFileURIToPath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"file:///C:/work/a.go", "C:/work/a.go"},
		{"file:///home/u/a.go", "/home/u/a.go"},
		{`C:\work\a.go`, `C:\work\a.go`},
		{"", ""},
	}
	for _, c := range cases {
		if got := fileURIToPath(c.in); got != c.want {
			t.Errorf("fileURIToPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// parsePromptInput:多个文本块合并、resource_link 还原路径、未知类型忽略。
func TestParsePromptBlocks(t *testing.T) {
	in, err := parsePromptInput([]contentBlock{
		{Type: "text", Text: "第一段"},
		{Type: "audio", Data: "AAAA"},
		{Type: "text", Text: "   "},
		{Type: "resource_link", URI: "file:///C:/work/a.go"},
		{Type: "text", Text: "第二段"},
	})
	if err != nil {
		t.Fatalf("parsePromptInput 报错: %v", err)
	}
	if in.Text != "第一段\n\n第二段" {
		t.Errorf("text = %q", in.Text)
	}
	if !strings.Contains(in.Text, "第二段") {
		t.Error("缺第二段文本")
	}
	if len(in.Files) != 1 || in.Files[0] != "C:/work/a.go" {
		t.Errorf("files = %v, want [C:/work/a.go]", in.Files)
	}
	if len(in.Images) != 0 || len(in.Resources) != 0 {
		t.Errorf("不应解出图片/资源: %+v %+v", in.Images, in.Resources)
	}
}
