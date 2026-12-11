package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"felix/agent"
)

/* ================= 协同 agent 的运行编排与宿主适配 =================
 *
 * 一个协同 agent 的一次「跑」= 借用主引擎(agent.Engine)跑一轮普通对话:
 *   - 用同一个 Engine 是为了复用它的取消表与引导表 —— 外部仍能 Stop(requestId)
 *     和 InjectGuidance(agentConvId) 给它刹车、给它递话;
 *   - 但宿主换成 collabHost:事件走独立 topic(collab:progress)而不是 chat:stream,
 *     工具集去掉「再派单」这类只有主对话才该有的能力,人机交互一律降级为拒绝;
 *   - 工作区与模型与主对话共享(ws 由主对话解析后传入,CurrentModel 也按主对话取)。
 *
 * 已知并发串扰(接受):agent 包里的「上下文压力」「工具描述精简」是包级原子量,
 * 主对话与多个协同 agent 同时跑时会互相覆盖 —— 只影响工具结果预览长度与 schema
 * 描述是否截短,不影响正确性。要彻底消除得把它们搬进 Engine 实例。
 */

// collabEventTopic 协同过程事件的 Wails topic(与 chat:stream 并列,互不干扰)。
const collabEventTopic = "collab:progress"

// collabMainOnlyTools 只有主对话能用的协同工具:派单、发信、收信、销毁。
// 协同 agent 看不到它们 —— 协同只有一层,不允许再往下派生。
var collabMainOnlyTools = map[string]bool{
	"agent_spawn": true, "agent_send": true, "agent_inbox": true, "agent_stop": true,
}

// collabAgentOnlyTools 只有协同 agent 能用的工具:向主对话提问与上报。
var collabAgentOnlyTools = map[string]bool{
	"agent_ask": true, "agent_report": true,
}

// isCollabTool 判断是否协同专用工具(主对话侧的工具集据此屏蔽 ask/report)。
func isCollabTool(name string) bool {
	return collabMainOnlyTools[name] || collabAgentOnlyTools[name]
}

/* ---------------- 宿主适配 ---------------- */

// collabHost 协同 agent 的宿主:包一层 App,只改动它与主对话不该共享的部分。
type collabHost struct {
	app      *App
	mainConv string
	agentId  string

	mu     sync.Mutex
	answer string // 最近一轮 done 事件的正文(收尾时作为 assistant 历史)
	err    string // error 事件文本
}

// compile-time 断言
var _ agent.Host = (*collabHost)(nil)

// Emit 把引擎事件压缩成面板可见的状态与活动行。
// 正文增量(text_delta/think_delta)不转发:协同 agent 的逐字输出没有展示位,
// 面板看的是「第几轮、在干什么」,整段正文由 done 事件一次性取回。
func (h *collabHost) Emit(ev agent.StreamEvent) {
	m := h.app.CollabManager()
	switch ev.Kind {
	case "start":
		m.setStatus(h.mainConv, h.agentId, collabStatusRunning, "开始分析")
		h.notify("status", "开始运行", collabStatusRunning, 0)
	case "tool_begin":
		line := "调用 " + ev.Tool
		m.noteActivity(h.mainConv, h.agentId, line)
		h.notify("log", line, collabStatusRunning, ev.Round)
	case "tool_result":
		tail := ev.Result
		if ev.Error != "" {
			tail = "失败:" + ev.Error
		}
		line := "完成 " + ev.Tool + " · " + collabClip(tail, 120)
		m.noteActivity(h.mainConv, h.agentId, line)
		h.notify("log", line, collabStatusRunning, ev.Round)
	case "done":
		h.mu.Lock()
		h.answer = strings.TrimSpace(ev.Content)
		h.mu.Unlock()
		h.notify("log", "本轮结束", "", ev.Round)
	case "error":
		h.mu.Lock()
		h.err = strings.TrimSpace(ev.Error)
		h.mu.Unlock()
		h.notify("log", "出错:"+collabClip(ev.Error, 160), collabStatusError, ev.Round)
	case "guidance_lost":
		// 收尾时仍未消费的来信:本轮已经结束,它不会再进模型上下文。
		// 不重投(重投会立刻唤醒它、可能自我循环),但必须在面板上留痕 ——
		// 全文在协同面板的消息往来里,用户能看见并决定要不要再发一次。
		h.notify("log", "有一条来信未送达(本轮已结束):"+collabClip(ev.Content, 120), "", ev.Round)
	}
}

// notify 推一条协同事件给前端面板(未初始化时为空操作)。
func (h *collabHost) notify(kind, text, status string, round int) {
	h.app.emitCollab(CollabEvent{
		ConvId: h.mainConv, AgentId: h.agentId, Kind: kind,
		Text: text, Status: status, Round: round,
	})
}

// AskTool 协同 agent 无人值守:需要用户确认的调用一律拒绝。
// (工作区内的写操作在 auto 模式下不会走到这里;越界写在工具内部就会报错。)
func (h *collabHost) AskTool(ctx context.Context, ev agent.StreamEvent, toolName, args string) bool {
	return false
}

// AskLoop 检测到疑似循环:协同 agent 没有人可以问,继续让它跑,
// 真正的刹车是 agent_stop / 面板的销毁按钮。
func (h *collabHost) AskLoop(ctx context.Context, req agent.StreamRequest, detail string) bool {
	return true
}

// AskForm 协同 agent 无法向用户发表单:引导它改用 agent_ask 问主对话。
func (h *collabHost) AskForm(ctx context.Context, convId, requestId, callId, formJSON string) (string, error) {
	return "", fmt.Errorf("协同 agent 无法直接向用户提问,请改用 agent_ask 向主对话提问")
}

// ToolSchemas 协同 agent 的工具集:主对话的内置 + MCP,去掉「再派单」那一类。
func (h *collabHost) ToolSchemas(disabled map[string]bool, model string) []map[string]any {
	return h.app.toolSchemasFor(disabled, model, true)
}

// FindTool 协同 agent 不允许调用「只有主对话能用」的工具(未知工具)。
func (h *collabHost) FindTool(name string) (*agent.Tool, bool) {
	if collabMainOnlyTools[name] {
		return nil, false
	}
	return h.app.FindTool(name)
}

// ExecuteTool 执行工具(工具内部的 convId 是协同 agent 的 id,工作区已映射回主对话)。
func (h *collabHost) ExecuteTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if collabMainOnlyTools[name] {
		return "", fmt.Errorf("协同 agent 不能再派单:只有主对话能调用 %s", name)
	}
	return h.app.ExecuteTool(ctx, name, args)
}

// Compact 上下文压缩(协同 agent 自己的历史,按它自己的 convId 落盘)。
func (h *collabHost) Compact(ctx context.Context, convId, baseURL, apiKey string, messages *[]map[string]any, ctxLimit int) (int, int, string) {
	return h.app.Compact(ctx, convId, baseURL, apiKey, messages, ctxLimit)
}

// FeedResult 工具结果回填。
func (h *collabHost) FeedResult(convId, toolName string, args json.RawMessage, result string, err error) (string, string) {
	return h.app.FeedResult(convId, toolName, args, result, err)
}

// SystemContext 协同 agent 的 system prompt 附加段:先讲清它的身份与通信手段,
// 再照常注入工作区记忆与技能索引(它与主对话共享同一份)。
func (h *collabHost) SystemContext(ws string) string {
	role := promptText("collab", map[string]any{
		"Name": h.agentId,
		"Task": "",
	})
	base := h.app.SystemContext(ws)
	if strings.TrimSpace(role) == "" {
		return base
	}
	if strings.TrimSpace(base) == "" {
		return role
	}
	return role + "\n\n" + base
}

func (h *collabHost) HTTPClient() *http.Client { return h.app.HTTPClient() }

// ToolAskConfirmed 协同 agent 没有任何「已确认」的工具调用。
func (h *collabHost) ToolAskConfirmed(callId string) bool { return false }

// OutsideWriteTarget 返回空串:协同 agent 不做工作区外写入确认,
// 越界写会由写工具自己的归属校验直接失败(无人值守不留悬空确认条)。
func (h *collabHost) OutsideWriteTarget(tool string, args json.RawMessage, ws string) string {
	return ""
}

func (h *collabHost) ToolLabel(name string) string { return h.app.ToolLabel(name) }

func (h *collabHost) RegisterBgTask(task agent.BgTask) { h.app.RegisterBgTask(task) }

func (h *collabHost) GetBgTask(ctx context.Context, id string) (agent.BgTask, error) {
	return h.app.GetBgTask(ctx, id)
}

func (h *collabHost) LoadSkill(ctx context.Context, name, ws string) (string, error) {
	return h.app.LoadSkill(ctx, name, ws)
}

func (h *collabHost) VisionDescribe(ctx context.Context, dataURI, prompt string) (string, error) {
	return h.app.VisionDescribe(ctx, dataURI, prompt)
}

func (h *collabHost) ContextOverrides(model string) (int, int, float64) {
	return h.app.ContextOverrides(model)
}

// CurrentModel 协同 agent 跟随主对话的模型(主对话切换后下一次请求即用新模型)。
func (h *collabHost) CurrentModel(convId string) string {
	return h.app.CurrentModel(h.mainConv)
}

// CollabManager 让协同工具在协同宿主下同样能拿到管理器。
func (h *collabHost) CollabManager() *collabManager { return h.app.CollabManager() }

/* ---------------- 运行编排 ---------------- */

// emitCollab 推送协同过程事件(未初始化 Wails 上下文时为空操作)。
func (a *App) emitCollab(ev CollabEvent) {
	if a == nil {
		return
	}
	if a.collabEmitHook != nil {
		a.collabEmitHook(ev)
		return
	}
	if a.ctx == nil {
		return
	}
	runtime.EventsEmit(a.ctx, collabEventTopic, ev)
}

// collabStart 启动(或唤醒)一个协同 agent 跑一轮对话。
//
// 返回 false 表示这次没有可跑的内容(没有未读来信,历史也已经是完整的)。
// 已在运行时直接返回 true,不重复启动 —— 来信会在下一轮由 guidance 注入。
func (a *App) collabStart(mainConv, agentId string) (bool, error) {
	m := a.CollabManager()
	if m == nil {
		return false, fmt.Errorf("协同管理器未初始化")
	}
	v, ok := m.get(mainConv, agentId)
	if !ok {
		return false, fmt.Errorf("没有这个协同 agent")
	}
	switch v.Status {
	case collabStatusStopped:
		return false, fmt.Errorf("协同 agent %s 已被销毁", v.Name)
	case collabStatusDone:
		return false, fmt.Errorf("协同 agent %s 已上报完成", v.Name)
	case collabStatusRunning:
		return true, nil
	}
	cfg := a.loadSettings()
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return false, fmt.Errorf("未配置 API 密钥,请先在设置中填写")
	}
	baseURL := strings.TrimRight(cfg.APIServer, "/")
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}
	model := resolveModel(a.CurrentModel(mainConv), cfg)
	if model == "" {
		return false, fmt.Errorf("未配置模型,请先在设置中添加")
	}
	ws, err := workspaceFor(mainConv)
	if err != nil {
		return false, err
	}
	// 取走未读来信作为本轮的输入;没有来信时首轮用派单原话,之后的轮次无事可做
	msgs := m.unreadFor(mainConv, agentId)
	prompt := renderCollabInbox(m, mainConv, msgs)
	if prompt == "" {
		if len(v.Turns) == 0 {
			prompt = v.Task
		} else {
			return false, nil
		}
	}
	m.setStatus(mainConv, agentId, collabStatusRunning, "开始分析")
	m.addRound(mainConv, agentId)
	m.addTurn(mainConv, agentId, "user", prompt)
	go a.collabRun(mainConv, v, prompt, cfg, ws, baseURL, apiKey, model)
	return true, nil
}

// collabRun 在后台跑一轮:调引擎、收事件、收尾(状态 + 正文入史 + 有新来信则再唤醒)。
func (a *App) collabRun(mainConv string, v collabAgentView, prompt string, cfg Settings, ws, baseURL, apiKey, model string) {
	m := a.CollabManager()
	requestId := fmt.Sprintf("collab-%s-%d", v.ID, time.Now().UnixNano())
	host := &collabHost{app: a, mainConv: mainConv, agentId: v.ID}
	m.bindRun(mainConv, v.ID, requestId, func() { a.engine.Stop(requestId) })

	req := agent.StreamRequest{
		ConvId:    v.ID,
		RequestId: requestId,
		Model:     model,
		Prompt:    prompt,
		History:   collabHistory(v.Turns),
	}
	a.engine.RunWith(host, req, cfg.agentConfig(), ws, baseURL, apiKey, model)

	host.mu.Lock()
	answer, errText := host.answer, host.err
	host.mu.Unlock()

	cur, ok := m.get(mainConv, v.ID)
	if !ok || cur.Status == collabStatusStopped {
		return // 用户已销毁:状态不再改写
	}
	if strings.TrimSpace(answer) != "" {
		m.addTurn(mainConv, v.ID, "assistant", answer)
	}
	if cur.Status != collabStatusDone {
		status, line := collabStatusIdle, "本轮结束,等待新消息"
		if errText != "" {
			status, line = collabStatusError, "运行失败:"+collabClip(errText, 160)
		}
		m.setStatus(mainConv, v.ID, status, line)
		a.emitCollab(CollabEvent{ConvId: mainConv, AgentId: v.ID, Kind: "status", Status: status, Text: line})
	}
	// 收尾时又有新来信(await 期间主对话发的)→ 立刻再跑一轮
	if m.hasUnread(mainConv, v.ID) {
		_, _ = a.collabStart(mainConv, v.ID)
	}
}

// CollabStart 启动/唤醒一个协同 agent(供工具层经接口调用,见 collab_tools.go 的 collabRunner)。
func (a *App) CollabStart(mainConv, agentId string) (bool, error) {
	return a.collabStart(mainConv, agentId)
}

// CollabStart 协同宿主下的同一入口(协同侧看不到派单工具,这里仅供接口完整性)。
func (h *collabHost) CollabStart(mainConv, agentId string) (bool, error) {
	return h.app.collabStart(mainConv, agentId)
}

// takeCollabInbox 取走主对话的「离线来信」:主对话没在跑的时候,协同 agent 发来的
// 消息只能留在信箱里;用户下一次发送时把它们前置到本轮输入的最前面。
// 返回渲染好的文本(空串 = 没有来信)。
func (a *App) takeCollabInbox(convId string) string {
	convId = strings.TrimSpace(convId)
	if convId == "" || isCollabConv(convId) {
		return ""
	}
	m := a.CollabManager()
	if m == nil {
		return ""
	}
	msgs := m.unreadFor(convId, collabMain)
	if len(msgs) == 0 {
		return ""
	}
	if len(msgs) > collabInboxPrefixMax {
		msgs = msgs[len(msgs)-collabInboxPrefixMax:]
	}
	var b strings.Builder
	b.WriteString("[协同来信 · 你派出去的协同 agent 在你不在时发来的消息]\n")
	for _, msg := range msgs {
		fmt.Fprintf(&b, "- [%s] %s:%s\n", msg.Kind, m.nameOf(convId, msg.From), msg.Text)
	}
	return strings.TrimSpace(b.String())
}

// collabInboxPrefixMax 前置到主对话输入的来信条数上限(再多就只带最近的这些)。
const collabInboxPrefixMax = 10

// collabHistory 把纯文本历史还原成对话消息(协同 agent 续跑的输入)。
func collabHistory(turns []collabTurn) []agent.ChatMsg {
	out := make([]agent.ChatMsg, 0, len(turns))
	for _, t := range turns {
		if strings.TrimSpace(t.Text) == "" {
			continue
		}
		out = append(out, agent.ChatMsg{Role: t.Role, Content: t.Text})
	}
	return out
}

// renderCollabInbox 把一批来信渲染成本轮的用户输入。
func renderCollabInbox(m *collabManager, mainConv string, msgs []collabMsg) string {
	if len(msgs) == 0 {
		return ""
	}
	var b strings.Builder
	for _, msg := range msgs {
		switch msg.Kind {
		case collabKindTask:
			b.WriteString("## 你的任务\n" + msg.Text + "\n\n")
		case collabKindGuide:
			b.WriteString("## 主对话的引导\n" + msg.Text + "\n\n")
		case collabKindAnswer:
			b.WriteString("## 主对话对你问题的回复\n" + msg.Text + "\n\n")
		case collabKindAsk, collabKindReport, collabKindNote:
			b.WriteString("## 来自 " + m.nameOf(mainConv, msg.From) + " 的消息\n" + msg.Text + "\n\n")
		default:
			b.WriteString("## 新消息\n" + msg.Text + "\n\n")
		}
	}
	return strings.TrimSpace(b.String())
}

// nameOf 把 peer id 译成可读名字(主对话统一显示为「主对话」)。
func (m *collabManager) nameOf(mainConv, id string) string {
	if id == collabMain || strings.TrimSpace(id) == "" {
		return "主对话"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	if ag := findCollabAgent(st, id); ag != nil {
		return ag.Name
	}
	return id
}
