package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"felix/acp"
	"felix/agent"
)

/* ================= ACP 宿主桥(felix --acp 的对话实现) =================
 *
 * 协议层在 acp/ 子包(只懂 JSON-RPC 与 ACP 消息形状),这里负责把协议方法接到
 * Felix 现有的对话链路上:一轮 session/prompt 就是一次 agent.Engine.Run,
 * 引擎发出的 StreamEvent 换成 ACP 的 session/update 通知。
 *
 * 三个约定:
 *   - 会话 = 对话:session/new 的 cwd 登记成该对话的工作区,于是写工具落在用户
 *     在编辑器里打开的项目目录里(越界仍走既有的确认逻辑);
 *   - 多轮历史由本桥维护(引擎是无状态的,每轮吃全量历史,与前端一致);
 *     上下文压缩的摘要与覆盖条数在这里回写,避免每轮把同样的旧对话重新压一遍;
 *   - 无窗口环境下没有「前端」,三类人机交互改由本桥接管(见 acpInteractions):
 *     工具授权 → session/request_permission,表单 → 直接告知不支持,循环检测 → 结束本轮。
 */

// acpInteractions 三类「需要人」的交互在 ACP 模式下的接管点。
// App 上该字段为 nil 表示正常 GUI 行为(见 acp_hooks.go 的调用点)。
type acpInteractions interface {
	askTool(ctx context.Context, ev StreamEvent, toolName, args string) bool
	askForm(ctx context.Context, convId, requestId, callId, formJSON string) (string, error)
	askLoop(ctx context.Context, req StreamRequest, detail string) bool
}

var _ acpInteractions = (*acpHost)(nil)

// acpSession 一个 ACP 会话(= 一个对话)。
type acpSession struct {
	thinking string
	toolArgs map[string]string
	id       string // ACP sessionId(同时用作对话 id)
	convId   string
	ws       string

	mu       sync.Mutex
	history  []agent.ChatMsg
	summary  string // 已压缩旧对话的摘要
	covered  int    // 摘要覆盖的历史条数(与前端 compactedCount 同口径)
	reqId    string // 正在处理的请求 id(取消时寻址引擎用)
	running  bool
	canceled bool
	// lastAssistant 本轮已流出的正文(下一轮作为 assistant 历史回传)
	lastAssistant string
	// textBySeg / textOrder 本轮正文按段累积(段 id → 文本,到达顺序);
	// rollback 事件按段 id 移除失败尝试的正文,不让它混进上一行的历史。
	textBySeg map[string]*strings.Builder
	textOrder []string
	allow     map[string]bool // 用户选过 allow_always 的工具名
	client    acp.Client      // 本轮所属客户端(工具授权要回问它)
}

// assistantTextLocked 按段到达顺序拼回本轮正文(调用方须持有 s.mu)。
func (s *acpSession) assistantTextLocked() string {
	var b strings.Builder
	for _, id := range s.textOrder {
		b.WriteString(s.textBySeg[id].String())
	}
	return b.String()
}

// acpHost 实现 acp.Agent:会话管理 + 一轮对话 + 取消。
type acpHost struct {
	app *App

	mu       sync.Mutex
	seq      int
	sessions map[string]*acpSession
	sinks    map[string]*acpSink // requestId → 该轮的事件通道
}

func newACPHost(app *App) *acpHost {
	return &acpHost{
		app:      app,
		sessions: map[string]*acpSession{},
		sinks:    map[string]*acpSink{},
	}
}

/* ---------------- 模型选择 ---------------- */

// Models 返回这个会话可选的模型与当前选中项。
//
// 候选集就是设置里的模型列表(与 GUI 的模型下拉同一份,不另设白名单):用户在
// Felix 设置里维护的那几个模型,ACP 客户端就能选那几个。
func (h *acpHost) Models(_ context.Context, sessionID string) (acp.SessionModels, error) {
	s, ok := h.session(sessionID)
	if !ok {
		return acp.SessionModels{}, fmt.Errorf("未知会话: %s", sessionID)
	}
	cfg := h.app.loadSettings()
	out := acp.SessionModels{AvailableModels: make([]acp.ModelInfo, 0, len(cfg.Models))}
	for _, name := range cfg.Models {
		out.AvailableModels = append(out.AvailableModels, acp.ModelInfo{
			ModelID:     name,
			Name:        name,
			Description: modelDescription(cfg, name),
		})
	}
	// 切过就看记录;没切过给默认模型(空串会让客户端下拉没有选中项)
	if out.CurrentModelID = h.app.CurrentModel(sessionID); out.CurrentModelID == "" {
		out.CurrentModelID = resolveModel("", cfg)
	}
	s.mu.Lock()
	level := s.thinking
	s.mu.Unlock()
	out.ThoughtLevel = acpThoughtOption(out.CurrentModelID, level)
	return out, nil
}

// 保留会话偏好;新模型不提供该档时按桌面端的第二档回退。
func acpThoughtOption(model, level string) *acp.SessionConfigOption {
	caps := agent.ThinkingCapabilities(model)
	if caps.Mode == agent.CapsModeNone || len(caps.Options) < 2 {
		return nil
	}
	o := &acp.SessionConfigOption{ID: acp.ThoughtLevelID, Category: acp.ThoughtLevelID, Name: "思考等级", Description: caps.Note, Type: "select", CurrentValue: caps.Options[1].Value}
	for _, v := range caps.Options {
		if v.Value == level {
			o.CurrentValue = level
		}
		o.Options = append(o.Options, acp.SessionConfigSelectOption{Value: v.Value, Name: v.Label, Description: v.Desc})
	}
	return o
}

func (h *acpHost) SetThoughtLevel(ctx context.Context, id, value string) (acp.SessionModels, error) {
	m, err := h.Models(ctx, id)
	if err != nil {
		return m, err
	}
	if m.ThoughtLevel != nil {
		for _, v := range m.ThoughtLevel.Options {
			if v.Value == value {
				s, ok := h.session(id)
				if !ok {
					return m, fmt.Errorf("未知会话: %s", id)
				}
				s.mu.Lock()
				s.thinking = value
				s.mu.Unlock()
				m.ThoughtLevel.CurrentValue = value
				return m, nil
			}
		}
	}
	return m, fmt.Errorf("模型 %s 不支持思考等级 %q", m.CurrentModelID, value)
}

// SetModel 切换该会话使用的模型。
//
// 记录进 convModel(与 GUI 切换模型同一个落点),引擎每轮经 Host.CurrentModel
// 读取,所以在一轮工具调用循环中途切换也生效。不在模型列表里的名字直接报错:
// 静默换成别的模型会让用户以为切成功了。
func (h *acpHost) SetModel(_ context.Context, sessionID, modelID string) (acp.SessionModels, error) {
	if _, ok := h.session(sessionID); !ok {
		return acp.SessionModels{}, fmt.Errorf("未知会话: %s", sessionID)
	}
	cfg := h.app.loadSettings()
	modelID = strings.TrimSpace(modelID)
	if !slices.Contains(cfg.Models, modelID) {
		return acp.SessionModels{}, fmt.Errorf("模型 %q 不在设置里的模型列表中", modelID)
	}
	h.app.SetConversationModel(sessionID, modelID)
	return h.Models(context.Background(), sessionID)
}

// modelDescription 给下拉用的补充说明(上下文窗口),没配窗口就留空。
func modelDescription(cfg Settings, name string) string {
	if v := modelCtxInput(cfg, name); v > 0 {
		return fmt.Sprintf("上下文 %d tokens", v)
	}
	return ""
}

/* ---------------- 会话 ---------------- */

// NewSession 创建会话:校验 cwd 并把该目录登记为这个对话的工作区。
func (h *acpHost) NewSession(_ context.Context, p acp.NewSessionParams) (string, error) {
	ws, err := normalizeSessionCwd(p.Cwd)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	h.seq++
	convId := fmt.Sprintf("acp-%d-%d", time.Now().UnixNano(), h.seq)
	h.mu.Unlock()

	idx, err := loadWorkspaceIndex()
	if err != nil {
		return "", err
	}
	// 显式登记(不是懒创建):session 的工作区就是客户端打开的项目目录
	if err := idx.set(convId, ws); err != nil {
		return "", err
	}
	s := &acpSession{thinking: h.app.loadSettings().DefaultThinking, id: convId, convId: convId, ws: ws, allow: map[string]bool{}}
	h.mu.Lock()
	h.sessions[convId] = s
	h.mu.Unlock()
	// 客户端随会话下发的 MCP server(stdio/http/sse):登记进 MCP 管理器,
	// 本会话的工具列表里随后就有它们的工具。同名以用户设置里的为准(见 App.mcpServers)。
	if cfgs := acpMCPServerConfigs(p.McpServers); len(cfgs) > 0 {
		h.app.AttachClientMCPServers(cfgs)
	}
	return convId, nil
}

// acpMCPServerConfigs 把协议里的 mcpServers 转成 Felix 自己的 server 配置。// 非法项(空名、stdio 缺 command、http/sse 缺 url、未知类型)逐条丢弃并记日志:
// 一个坏条目不该让整次 session/new 失败——会话照常可用,只是少了那个 server。
func acpMCPServerConfigs(list []acp.MCPServer) []MCPServerConfig {
	out := make([]MCPServerConfig, 0, len(list))
	for _, s := range list {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			log.Printf("ACP mcpServers: 丢弃一个没有名字的 server")
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(s.Type))
		if typ == "" {
			typ = "stdio" // 协议:省略 type 即 stdio
		}
		sc := MCPServerConfig{Name: name, Type: typ, Enabled: true}
		switch typ {
		case "stdio":
			cmd := strings.TrimSpace(s.Command)
			if cmd == "" {
				log.Printf("ACP mcpServers: server %q 是 stdio 型但缺少 command,已丢弃", name)
				continue
			}
			sc.Command, sc.Args = cmd, s.Args
			sc.Env = envVarMap(s.Env)
		case "http", "streamable-http", "sse":
			url := strings.TrimSpace(s.URL)
			if url == "" {
				log.Printf("ACP mcpServers: server %q 缺少 url,已丢弃", name)
				continue
			}
			sc.URL, sc.Headers = url, envVarMap(s.Headers)
		default:
			log.Printf("ACP mcpServers: server %q 的类型 %q 不支持,已丢弃", name, s.Type)
			continue
		}
		out = append(out, sc)
	}
	return out
}

// envVarMap 把协议里的 [{name,value}] 列表转成 map(空名字项忽略)。
func envVarMap(vars []acp.EnvVar) map[string]string {
	if len(vars) == 0 {
		return nil
	}
	m := make(map[string]string, len(vars))
	for _, v := range vars {
		if k := strings.TrimSpace(v.Name); k != "" {
			m[k] = v.Value
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

// normalizeSessionCwd 校验并规范化客户端给的工作目录。
func normalizeSessionCwd(cwd string) (string, error) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return "", errors.New("session/new 缺少 cwd")
	}
	if p := fileURIPath(cwd); p != "" {
		cwd = p
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return "", fmt.Errorf("cwd 不是合法路径: %w", err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("cwd 不可访问: %w", err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("cwd 不是目录: %s", abs)
	}
	return abs, nil
}

// fileURIPath 兼容客户端传 file:///C:/x 形式的工作目录。
func fileURIPath(p string) string {
	if !strings.HasPrefix(strings.ToLower(p), "file:") {
		return ""
	}
	trimmed := strings.TrimPrefix(strings.TrimPrefix(p, "file:"), "//")
	trimmed = strings.ReplaceAll(trimmed, "%20", " ")
	if len(trimmed) > 2 && trimmed[0] == '/' && trimmed[2] == ':' {
		trimmed = trimmed[1:]
	}
	return trimmed
}

func (h *acpHost) session(id string) (*acpSession, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	return s, ok
}

// Cancel 取消该会话正在处理的一轮(session/cancel 通知)。
func (h *acpHost) Cancel(sessionID string) {
	s, ok := h.session(sessionID)
	if !ok {
		return
	}
	s.mu.Lock()
	reqId := s.reqId
	if reqId != "" {
		s.canceled = true
	}
	s.mu.Unlock()
	if reqId != "" {
		h.app.StopStream(reqId)
	}
}

/* ---------------- 一轮对话 ---------------- */

// Prompt 处理一轮用户输入:走既有对话链路(StartStream),把过程事件翻成 ACP 通知。
func (h *acpHost) Prompt(ctx context.Context, p acp.PromptRequest, c acp.Client) (string, error) {
	s, ok := h.session(p.SessionID)
	if !ok {
		return "", fmt.Errorf("未知会话: %s", p.SessionID)
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return "", errors.New("该会话正在处理上一轮请求")
	}
	reqId := h.nextRequestID()
	s.reqId, s.running = reqId, true
	s.client = c
	s.canceled = false
	thinking := s.thinking
	history := append([]agent.ChatMsg(nil), s.history...)
	summary, covered := s.summary, s.covered
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.running = false
		s.client = nil
		s.toolArgs = nil
		s.reqId = ""
		s.mu.Unlock()
	}()

	h.addSink(reqId)
	defer h.removeSink(reqId)

	req := StreamRequest{
		Prompt:           p.Text,
		History:          history,
		ConvId:           s.convId,
		RequestId:        reqId,
		CompactedSummary: summary,
		CompactedCount:   covered,
	}
	h.applyModelBudget(&req)
	req.Thinking = thinking
	if o := acpThoughtOption(req.Model, thinking); o != nil {
		req.Thinking = o.CurrentValue
	}
	for _, path := range p.Files {
		info, err := os.Stat(path)
		if err != nil {
			continue // 客户端给的死路径不发给模型(只会让它白调工具)
		}
		req.Files = append(req.Files, agent.FileInput{Path: path, Name: filepath.Base(path), IsDir: info.IsDir()})
	}
	// ACP 内联的图片与内嵌文本资源:落到该对话的附件目录(与 GUI 粘贴图片同一个位置),
	// 之后与普通附件一样只带本地路径,模型用 view_image / read 自行查看(不直发 vision)。
	images, err := saveACPImages(s.convId, p.Images)
	if err != nil {
		return "", err
	}
	resourceFiles, err := saveACPResources(s.convId, p.Resources)
	if err != nil {
		return "", err
	}
	req.Images = append(req.Images, images...)
	req.Files = append(req.Files, resourceFiles...)
	// 附件路径清单用与 GUI 完全相同的模板(用户消息里只带路径,不预读内容);
	// 拼完清空 Files / Images,避免宿主 runAgent 再加一遍。
	attachAttachmentPrefix(&req)
	userText := req.Prompt
	req.Files = nil
	req.Images = nil

	sink := h.sinkFor(reqId).events
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				log.Printf("ACP 对话 panic: %v\n%s", r, debug.Stack())
			}
		}()
		h.app.StartStream(req)
	}()

	stopReason := ""
	canceled := false
	var streamErr error
	consume := func(ev StreamEvent) (string, bool) {
		if ev.Kind == "error" {
			msg := strings.TrimSpace(ev.Error)
			if msg == "" {
				msg = "对话失败"
			}
			streamErr = errors.New(msg)
			return "", true
		}
		if ev.Kind == "usage" && ev.Usage != nil && req.MaxContextTokens > 0 && ev.Usage.PromptTokens > 0 {
			h.update(c, s.id, map[string]any{"sessionUpdate": "usage_update", "used": ev.Usage.PromptTokens, "size": req.MaxContextTokens})
		}
		return h.handleEvent(s, c, ev)
	}
	/* 连接断开的信号:ctx.Done() 关闭后该 case 每轮都就绪,若不禁用它,select 会
	 * 反复命中这里空转(退出前占满一核,靠 serve 的 wg 10s 上限兜住)。第一次命中后
	 * 把局部 channel 置 nil(select 里的 nil channel 永不就绪),既保留排空语义又
	 * 消除忙等。 */
	ctxDone := ctx.Done()
loop:
	for {
		select {
		case ev := <-sink:
			if reason, terminal := consume(ev); terminal {
				stopReason = reason
				break loop
			}
		case <-ctxDone:
			// 连接断开:停掉这一轮,继续把事件排空,否则引擎会卡在发事件上
			h.app.StopStream(reqId)
			canceled = true
			ctxDone = nil
		case <-done:
			// StartStream 已返回:把缓冲里剩下的事件读完再收尾
			for {
				select {
				case ev := <-sink:
					if reason, terminal := consume(ev); terminal {
						stopReason = reason
					}
				default:
					break loop
				}
			}
		}
	}

	s.mu.Lock()
	wasCanceled := s.canceled || canceled
	if streamErr == nil && (stopReason != "" || wasCanceled) {
		s.history = append(s.history, ChatMsg{Role: "user", Content: userText})
	}
	if stopReason == acp.StopEndTurn && strings.TrimSpace(s.lastAssistant) != "" {
		s.history = append(s.history, ChatMsg{Role: "assistant", Content: s.lastAssistant})
	}
	s.lastAssistant = ""
	s.textBySeg = nil
	s.textOrder = nil
	s.mu.Unlock()

	switch {
	case wasCanceled:
		return acp.StopCancelled, nil
	case streamErr != nil:
		return "", streamErr
	case stopReason == "":
		return "", errors.New("本轮对话异常结束,没有收到终态事件")
	default:
		return stopReason, nil
	}
}

// applyModelBudget 按设置里的模型列表补齐模型与上下文预算(客户端不传这些)。
// 模型取「这个会话当前选中的」:客户端用 session/set_model 切过就按新模型算预算,
// 没切过则退回默认模型(resolveModel 的口径)。
func (h *acpHost) applyModelBudget(req *StreamRequest) {
	cfg := h.app.loadSettings()
	model := resolveModel(h.app.CurrentModel(req.ConvId), cfg)
	req.Model = model
	req.MaxContextTokens = modelCtxInput(cfg, model)
	if mc, ok := cfg.ModelContexts[model]; ok && mc.Output > 0 {
		req.MaxOutputTokens = mc.Output
	}
}

// handleEvent 把一个引擎事件翻成 ACP 通知;返回是否终态以及对应的 stopReason。
func (h *acpHost) handleEvent(s *acpSession, c acp.Client, ev StreamEvent) (string, bool) {
	switch ev.Kind {
	case "text_delta":
		h.update(c, s.id, acp.MessageChunk{SessionUpdate: acp.UpdateAgentMessage,
			Content: acp.TextContent{Type: "text", Text: ev.Delta}})
		// 记下本轮正文(按段累积),作为下一轮的历史
		s.mu.Lock()
		if s.textBySeg == nil {
			s.textBySeg = map[string]*strings.Builder{}
		}
		if _, ok := s.textBySeg[ev.SegId]; !ok {
			s.textOrder = append(s.textOrder, ev.SegId)
			s.textBySeg[ev.SegId] = new(strings.Builder)
		}
		s.textBySeg[ev.SegId].WriteString(ev.Delta)

		s.mu.Unlock()
	case "think_delta":
		h.update(c, s.id, acp.MessageChunk{SessionUpdate: acp.UpdateAgentThought,
			Content: acp.TextContent{Type: "text", Text: ev.Delta}})
	case "tool_begin":
		tc := acp.ToolCallUpdate{
			SessionUpdate: acp.UpdateToolCall,
			ToolCallID:    ev.CallId,
			Title:         acpToolTitle(ev),
			Name:          ev.Tool,
			Kind:          acpToolKind(ev.Tool),
			Status:        acp.ToolStatusInProgress,
		}
		if raw, ok := acpRawJSON(ev.Args); ok {
			tc.RawInput = raw
		}
		s.rememberToolCall(ev)
		tc.Locations = acpToolCallLocations(ev, s.ws)
		h.update(c, s.id, tc)
	case "tool_result":
		tc := acp.ToolCallUpdate{
			SessionUpdate: acp.UpdateToolCallUpdate,
			ToolCallID:    ev.CallId,
			Status:        acp.ToolStatusCompleted,
		}
		out := ev.Result
		if ev.Error != "" {
			tc.Status = acp.ToolStatusFailed
			out = "错误: " + ev.Error
		}
		tc.Content = []acp.ToolCallContent{{
			Type:    "content",
			Content: acp.TextContent{Type: "text", Text: truncate(out, 2000)},
		}}
		h.update(c, s.id, s.decorateToolResult(tc, ev, s.ws))
		h.acpEmitPlanUpdate(s, c, ev)
	case "context_compacted":
		// 摘要与覆盖条数各自独立回写:下一轮不再把同样的旧对话重新压一遍。
		// 摘要生成失败时 Summary 为空但 CoveredCount 仍有效(那段历史已丢弃);
		// 从前要求两者同时非空才回写,这样的压缩等于没记账,下一轮又重复压一次。
		// 覆盖条数为 0 的纯提示(正在压缩… / 仅清理工具结果)不推进计数。
		if ev.CoveredCount > 0 {
			s.mu.Lock()
			if ev.Summary != "" {
				s.summary = ev.Summary
			}
			s.covered += ev.CoveredCount
			s.mu.Unlock()
		}
	case "rollback":
		// 失败尝试回滚:被撤回的正文段不再计入历史,也不参与终态补齐。
		// 已经推给 ACP 客户端的增量收不回来(协议没有撤回),但会话历史必须干净。
		s.mu.Lock()
		if len(ev.SegIds) > 0 {
			drop := make(map[string]bool, len(ev.SegIds))
			for _, id := range ev.SegIds {
				drop[id] = true
			}
			for id := range drop {
				delete(s.textBySeg, id)
			}
			kept := s.textOrder[:0]
			for _, id := range s.textOrder {
				if !drop[id] {
					kept = append(kept, id)
				}
			}
			s.textOrder = kept

		}
		s.mu.Unlock()
	case "done":
		s.toolArgs = nil
		// done 事件里是全部轮次正文的拼接;单段增量已实时推过,这里只收尾。
		// 若模型一个增量都没流(极端情况),用 done.Content 补齐。
		s.mu.Lock()
		s.lastAssistant = s.assistantTextLocked()
		if strings.TrimSpace(s.lastAssistant) == "" && strings.TrimSpace(ev.Content) != "" {
			s.lastAssistant = ev.Content
			s.mu.Unlock()
			h.update(c, s.id, acp.MessageChunk{SessionUpdate: acp.UpdateAgentMessage,
				Content: acp.TextContent{Type: "text", Text: ev.Content}})
		} else {
			s.mu.Unlock()
		}
		return acp.StopEndTurn, true

	}
	return "", false
}

func (h *acpHost) update(c acp.Client, sessionID string, update any) {
	if c == nil {
		return
	}
	if err := c.Update(sessionID, update); err != nil {
		log.Printf("ACP 推送通知失败: %v", err)
	}
}

/* ---------------- 事件路由(emitHook → 本轮 sink) ---------------- */

func (h *acpHost) nextRequestID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	return fmt.Sprintf("acp-req-%d-%d", time.Now().UnixNano(), h.seq)
}

type acpSink struct {
	events chan StreamEvent
	closed chan struct{}
}

func (h *acpHost) addSink(reqId string) {
	h.mu.Lock()
	h.sinks[reqId] = &acpSink{make(chan StreamEvent, 1024), make(chan struct{})}
	h.mu.Unlock()
}

func (h *acpHost) removeSink(reqId string) {
	h.mu.Lock()
	close(h.sinks[reqId].closed)
	delete(h.sinks, reqId)
	h.mu.Unlock()
}

func (h *acpHost) sinkFor(reqId string) *acpSink {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sinks[reqId]
}

// dispatch 接管 App.emitHook:按 requestId 把事件投给对应的一轮对话。
func (h *acpHost) dispatch(ev StreamEvent) {
	ch := h.sinkFor(ev.RequestId)
	if ch == nil {
		return // 不属于任何进行中的轮次(或该轮已收尾)
	}
	select {
	case ch.events <- ev:
	case <-ch.closed: // 慢客户端施加背压,本轮退出时唤醒仍在发送的生产者
	}
}

/* ---------------- 三类人机交互的 ACP 实现 ---------------- */

// askTool 工具授权:问客户端(session/request_permission)。
// 只有普通询问可按工具缓存;强制确认必须逐次获准。
func (h *acpHost) askTool(ctx context.Context, ev StreamEvent, toolName, args string) bool {
	s, ok := h.session(ev.ConvId)
	if !ok {
		return false
	}
	s.mu.Lock()
	cacheable := ev.PermissionReason == "ask"
	if cacheable && s.allow[toolName] {
		s.mu.Unlock()
		return true
	}
	c := s.client
	s.mu.Unlock()
	if c == nil {
		return false
	}
	tc := acp.ToolCallUpdate{
		SessionUpdate: acp.UpdateToolCallUpdate,
		ToolCallID:    ev.CallId,
		Title:         acpToolTitle(StreamEvent{Tool: toolName, ToolLabel: ev.ToolLabel, Args: args}),
		Name:          toolName,
		Kind:          acpToolKind(toolName),
		Status:        acp.ToolStatusPending,
	}
	switch reason := ev.PermissionReason; {
	case strings.HasPrefix(reason, "critical:"):
		tc.Title = "【极危：" + strings.TrimPrefix(reason, "critical:") + "】" + tc.Title
	case reason == "shell" || reason == "external" || reason == "outside":
		tc.Title = "【高危：工作区外访问或执行】" + tc.Title
	case reason == "outsideRead":
		tc.Title = "【读取工作区外】" + tc.Title
	default:
		tc.Title = "【需授权】" + tc.Title
	}
	if raw, ok := acpRawJSON(args); ok {
		tc.RawInput = raw
	}
	options := []acp.PermissionOption{{OptionID: "allow-once", Name: "允许一次", Kind: acp.PermAllowOnce}}
	if cacheable {
		options = append(options, acp.PermissionOption{OptionID: "allow-always", Name: "本会话内允许 " + toolName, Kind: acp.PermAllowAlways})
	}
	options = append(options, acp.PermissionOption{OptionID: "reject-once", Name: "拒绝", Kind: acp.PermRejectOnce})
	opt, err := c.RequestPermission(ctx, acp.RequestPermissionParams{
		SessionID: s.id,
		ToolCall:  tc,
		Options:   options,
	})
	switch {
	case err == nil:
		if cacheable && opt == "allow-always" {
			s.mu.Lock()
			s.allow[toolName] = true
			s.mu.Unlock()
			return true
		}
		return opt == "allow-once"
	case acp.IsMethodNotFound(err):
		return false
	case errors.Is(err, acp.ErrCancelled) || errors.Is(err, context.Canceled):
		return false // 用户取消了本轮
	default:
		log.Printf("ACP 工具授权失败: %v", err)
		return false
	}
}

// askForm 表单:ACP 没有对应方法,直接告诉模型换种问法(不要重复调用 ask_user)。
func (h *acpHost) askForm(_ context.Context, _, _, _, _ string) (string, error) {
	return "当前环境(ACP 客户端)不支持表单填写。请不要调用 ask_user,直接在一次回复里向用户提出需要确认的问题,然后结束本轮。", nil
}

// askLoop 循环检测:无窗口环境下没人能点「继续」,结束本轮。
func (h *acpHost) askLoop(_ context.Context, _ StreamRequest, _ string) bool {
	return false
}

/* ---------------- 工具事件的展示细节 ---------------- */

// acpToolTitle 给工具调用一个人类可读标题:中文工具名 + 关键参数摘要。
func acpToolTitle(ev StreamEvent) string {
	label := ev.ToolLabel
	if label == "" {
		label = toolDisplayLabel(ev.Tool)
	}
	if label == "" {
		label = ev.Tool
	}
	if detail := acpArgSummary(ev.Args); detail != "" {
		return label + ":" + detail
	}
	return label
}

// acpArgSummary 从工具参数里挑一个最能说明「在干什么」的值。
func acpArgSummary(args string) string {
	args = strings.TrimSpace(args)
	if args == "" || args == "{}" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(args), &m); err != nil {
		return truncate(args, 40)
	}
	for _, key := range []string{"command", "path", "file_path", "pattern", "query", "url", "name", "skill"} {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			return truncate(strings.TrimSpace(v), 60)
		}
	}
	return ""
}

// acpToolKind 工具类别(客户端据此选图标,不影响执行)。
func acpToolKind(name string) string {
	switch {
	case isShellTool(name), name == "background":
		return acp.ToolKindExecute
	case name == "read", name == "ls", name == "view_image":
		return acp.ToolKindRead
	case name == "write", name == "edit":
		return acp.ToolKindEdit
	case name == "grep":
		return acp.ToolKindSearch
	case name == "web_fetch":
		return acp.ToolKindFetch
	case name == "ask_user", name == "show_files":
		return acp.ToolKindOther
	default:
		return acp.ToolKindOther
	}
}

// acpRawJSON 把工具参数字符串转成可直接内联进 JSON 的原始值(非 JSON 时丢弃)。
func acpRawJSON(args string) (json.RawMessage, bool) {
	args = strings.TrimSpace(args)
	if args == "" {
		return nil, false
	}
	var v any
	if err := json.Unmarshal([]byte(args), &v); err != nil {
		return nil, false
	}
	return json.RawMessage(args), true
}

/* ---------------- 入口:felix --acp ---------------- */

// acpModeRequested 命令行里出现了 --acp(无窗口、stdio 模式)。
func acpModeRequested(args []string) bool {
	for _, a := range args {
		if a == "--acp" {
			return true
		}
	}
	return false
}

// runACPAgent 以 ACP agent 形态启动:不创建窗口,stdin/stdout 就是协议通道,
// 日志一律走 stderr(stdout 只能有 JSON-RPC)。
func runACPAgent() int {
	log.SetOutput(os.Stderr)
	app := NewApp()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.ctx = ctx
	app.engine.SetBaseContext(ctx)

	host := newACPHost(app)
	app.acpHooks = host
	app.emitHook = host.dispatch

	// MCP server 后台连接(不阻塞首个请求);断开时工具列表自然缺项,不影响对话
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("ACP 模式 MCP 连接 panic: %v", r)
			}
		}()
		app.RefreshMCP()
	}()

	log.Printf("Felix 以 ACP agent 模式启动(stdio JSON-RPC v%d)", acp.ProtocolVersion)
	err := acp.Serve(ctx, os.Stdin, os.Stdout, host, acp.Implementation{
		Name:    "felix",
		Title:   "Felix",
		Version: acpVersion(),
	})
	cancel()
	app.killAllBackground()
	app.mcp.stopAutoReconnect()
	if err != nil {
		log.Printf("ACP 连接结束: %v", err)
		return 1
	}
	return 0
}

//go:embed wails.json
var acpBuildInfo []byte

func acpVersion() string {
	var cfg struct {
		Info struct{ ProductVersion string }
	}
	if json.Unmarshal(acpBuildInfo, &cfg) == nil && cfg.Info.ProductVersion != "" {
		return cfg.Info.ProductVersion
	}
	return "dev"
}
