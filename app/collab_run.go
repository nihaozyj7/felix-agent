package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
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
	// 重试也只给主对话:它是「让别人的活接着干」,协同侧没有这个权力
	"agent_retry": true,
	// 等待也只给主对话:两个协同 agent 互相等会一起卡死,协同之间一律走异步信箱
	"agent_wait": true,
	// 任务清单属于主对话:协同 agent 共享工作区但不能改主对话的 plan.md
	"plan": true,
}

// collabAgentOnlyTools 只有协同 agent 能用的工具:向主对话提问与上报。
var collabAgentOnlyTools = map[string]bool{
	"agent_ask": true, "agent_report": true,
}

// collabToolNames 全部协同工具(两侧并集,含两侧共用的 agent_transcript;
// 不含 plan —— 那是主对话本来就有的工具,只是协同侧不可用)。
// 用户设置「最大协同 agent 数」为 0(关闭协同)时,这些工具对模型完全不可见:
// 不把 schema 发给模型,免得每轮空耗固定 token 与描述。
var collabToolNames = map[string]bool{
	"agent_spawn": true, "agent_send": true, "agent_retry": true, "agent_inbox": true,
	"agent_transcript": true, "agent_stop": true, "agent_wait": true,
	"agent_ask": true, "agent_report": true,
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
	// 正在生成的正文(只留尾部,面板显示「它此刻在写什么」)
	curText  string
	textLen  int   // 本轮正文总字数(日志里报「写了 N 字」)
	lastPush int64 // 上次推 live 的时刻(节流用,ms)
	// seenCalls 已经记过数的工具调用 id(引擎对同一次调用会发多条 tool_begin)
	seenCalls map[string]bool
}

// markCall 登记一次工具调用;返回 false 表示这次调用已经记过了(同 callId 重复上报)。
func (h *collabHost) markCall(callId string) bool {
	if callId == "" {
		return true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.seenCalls == nil {
		h.seenCalls = map[string]bool{}
	}
	if h.seenCalls[callId] {
		return false
	}
	h.seenCalls[callId] = true
	return true
}

// collabLivePushMs 「正在写什么」的最小推送间隔:逐字转发会把面板刷爆,
// 400ms 既跟得上又不会让 WebView 一直在重排。
const collabLivePushMs = 400

// compile-time 断言
var _ agent.Host = (*collabHost)(nil)

// Emit 把引擎事件压缩成面板可见的状态、过程日志与「正在写什么」。
// 逐字增量(text_delta/think_delta)不整体转发:协同 agent 的正文没有独立气泡,
// 面板要的是「在做什么 + 写了什么」——正文走节流后的 live 尾部,全文由 done 取回。
func (h *collabHost) Emit(ev agent.StreamEvent) {
	m := h.app.CollabManager()
	/* 终态事件(done/error)上的 LostGuidance 是已经「标已读」却没被模型消费的引导:
	 * 不在这里退回未读,收尾后的 hasUnread 就看不到它,消息会永久丢失。 */
	if len(ev.LostGuidance) > 0 {
		if n := m.markGuidanceUndelivered(h.mainConv, h.agentId, ev.LostGuidance); n > 0 {
			for _, g := range ev.LostGuidance {
				h.log(collabLogMsg, "引导未进入本轮(本轮已收尾),已放回信箱等下一轮处理:"+collabClip(g, 120), ev.Round)
			}
		}
	}
	switch ev.Kind {
	case "start":
		// 引擎不发 start(那是宿主 App 自己发给前端的),留一个兜底:有就记一行
		m.setModelName(h.mainConv, h.agentId, ev.Model)
		h.log(collabLogStart, "开始请求 · 模型 "+firstNonEmpty(ev.Model, h.CurrentModel(h.agentId)), ev.Round)
	case "think_begin":
		m.noteActivity(h.mainConv, h.agentId, "思考中…")
		h.log(collabLogThink, "开始思考", ev.Round)
	case "think_end":
		h.log(collabLogThink, "思考结束", ev.Round)
	case "text_begin":
		m.noteActivity(h.mainConv, h.agentId, "输出正文…")
		h.log(collabLogText, "开始输出正文", ev.Round)
	case "text_delta":
		h.pushLive(ev.Delta, ev.Round)
	case "text_end":
		if n := h.takeTextLen(); n > 0 {
			h.log(collabLogText, fmt.Sprintf("正文段落完毕 · %d 字", n), ev.Round)
		}
	case "tool_begin":
		// 引擎对同一次调用会发两条 tool_begin(流里先报工具名、执行前补参数),
		// 计数与「用了哪些工具」必须按 callId 去重,否则一次调用被记两次。
		brief := collabArgsBrief(ev.Args)
		if h.markCall(ev.CallId) {
			m.noteToolCall(h.mainConv, h.agentId, ev.Tool)
		}
		line := "调用 " + ev.Tool + brief
		if brief == "" {
			line = "准备调用 " + ev.Tool
		}
		m.noteActivity(h.mainConv, h.agentId, line)
		h.log(collabLogTool, line, ev.Round)
	case "tool_progress":
		// 只有带正文的进度值得留一行(压缩子 agent 那类逐行日志太多,面板放不下)
		if strings.TrimSpace(ev.Result) != "" && !ev.Silent {
			h.log(collabLogTool, "进度 · "+collabClip(ev.Result, 120), ev.Round)
		}
	case "tool_result":
		tail := ev.Result
		kind := collabLogResult
		if ev.Error != "" {
			tail = "失败:" + ev.Error
			kind = collabLogErr
		}
		line := "完成 " + ev.Tool + " · " + collabClip(collabFirstLine(tail), 140)
		m.noteActivity(h.mainConv, h.agentId, line)
		h.log(kind, line, ev.Round)
	case "usage":
		m.addUsage(h.mainConv, h.agentId, ev.Usage)
		// 全 0 的用量是引擎的占位事件(部分上游不报 usage),不写进日志免成噪音
		if ev.Usage != nil && ev.Usage.PromptTokens+ev.Usage.CompletionTokens > 0 {
			h.log(collabLogUsage, fmt.Sprintf("token 用量 · 输入 %d / 输出 %d",
				ev.Usage.PromptTokens, ev.Usage.CompletionTokens), ev.Round)
		}
	case "context_compacted":
		h.log(collabLogStatus, fmt.Sprintf("压缩了上下文(覆盖 %d 条历史)", ev.CoveredCount), ev.Round)
	case "model_switched", "model_retry":
		h.log(collabLogStatus, collabClip(firstNonEmpty(ev.Content, ev.Error, ev.Kind), 140), ev.Round)
	case "loop_detected":
		h.log(collabLogStatus, "检测到疑似循环,继续执行", ev.Round)
	case "done":
		h.mu.Lock()
		h.answer = strings.TrimSpace(ev.Content)
		h.mu.Unlock()
		h.log(collabLogDone, fmt.Sprintf("本轮结束 · 正文 %d 字", len([]rune(strings.TrimSpace(ev.Content)))), ev.Round)
	case "error":
		h.mu.Lock()
		h.err = strings.TrimSpace(ev.Error)
		h.mu.Unlock()
		h.log(collabLogErr, "出错:"+collabClip(ev.Error, 160), ev.Round)
		h.notify("log", "出错:"+collabClip(ev.Error, 160), collabStatusError, ev.Round)
	case "guidance_lost":
		// 收尾时仍未消费的来信:本轮已经结束,它不会再进模型上下文。
		// 不重投(重投会立刻唤醒它、可能自我循环),但必须在面板上留痕 ——
		// 全文在协同面板的消息往来里,用户能看见并决定要不要再发一次。
		h.log(collabLogMsg, "有一条来信未送达(本轮已结束):"+collabClip(ev.Content, 120), ev.Round)
	}
}

// log 追加一行过程日志并推给面板(日志增量:只带新那一行)。
func (h *collabHost) log(kind, text string, round int) {
	if strings.TrimSpace(text) == "" {
		return
	}
	h.app.CollabManager().logLine(h.mainConv, h.agentId, kind, text)
	h.app.emitCollab(CollabEvent{
		ConvId: h.mainConv, AgentId: h.agentId, Kind: "log",
		LogKind: kind, Text: text, Round: round,
	})
}

// pushLive 累积正文增量并按 collabLivePushMs 节流推送尾部。
func (h *collabHost) pushLive(delta string, round int) {
	if delta == "" {
		return
	}
	now := time.Now().UnixMilli()
	h.mu.Lock()
	h.curText += delta
	h.textLen += len([]rune(delta))
	// 只留尾部两倍长度:转换 rune 是 O(n),正文再长也不会退化
	if r := []rune(h.curText); len(r) > collabLiveTail*2 {
		h.curText = string(r[len(r)-collabLiveTail*2:])
	}
	tail := h.curText
	if r := []rune(tail); len(r) > collabLiveTail {
		tail = string(r[len(r)-collabLiveTail:])
	}
	push := now-h.lastPush >= collabLivePushMs
	if push {
		h.lastPush = now
	}
	h.mu.Unlock()
	if !push {
		return
	}
	h.app.CollabManager().setLive(h.mainConv, h.agentId, tail)
	h.notify("live", tail, "", round)
}

// takeTextLen 取走并清零本段正文字数(text_end 报一句「写了多少字」)。
func (h *collabHost) takeTextLen() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.textLen
	h.textLen = 0
	return n
}

// notify 推一条协同事件给前端面板(未初始化时为空操作)。
func (h *collabHost) notify(kind, text, status string, round int) {
	h.app.emitCollab(CollabEvent{
		ConvId: h.mainConv, AgentId: h.agentId, Kind: kind,
		Text: text, Status: status, Round: round,
	})
}

// collabArgsBrief 把工具参数压成一行(面板日志用):取各字段的值拼起来并截断。
func collabArgsBrief(args string) string {
	args = strings.TrimSpace(args)
	if args == "" {
		return ""
	}
	var obj map[string]any
	brief := ""
	if err := json.Unmarshal([]byte(args), &obj); err == nil {
		parts := make([]string, 0, len(obj))
		for k, v := range obj {
			s := strings.TrimSpace(fmt.Sprint(v))
			if s == "" {
				continue
			}
			parts = append(parts, k+"="+s)
		}
		sort.Strings(parts)
		brief = strings.Join(parts, " ")
	} else {
		brief = args
	}
	brief = strings.Join(strings.Fields(brief), " ")
	if brief == "" {
		return ""
	}
	return " · " + collabClip(brief, 160)
}

// collabFirstLine 取多行文本的第一行非空内容(工具结果摘要在日志里只要一行)。
func collabFirstLine(s string) string {
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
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
// compact 由引擎按本会话窗口判定后显式传入。
func (h *collabHost) ToolSchemas(disabled map[string]bool, model string, compact bool) []map[string]any {
	return h.app.toolSchemasFor(disabled, model, true, compact)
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

// FeedResult 工具结果回填(ctx 带着本会话自己的上下文压力)。
func (h *collabHost) FeedResult(ctx context.Context, convId, toolName string, args json.RawMessage, result string, err error) (string, string) {
	return h.app.FeedResult(ctx, convId, toolName, args, result, err)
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

// CurrentModel 协同 agent 本轮使用的模型:设置里指定了专用协同模型就用它(不跟随主对话
// 切换);未指定时跟随主对话(主对话切换后下一次请求即用新模型)。每轮都重读设置,
// 所以运行中改设置也能在下一轮生效。
func (h *collabHost) CurrentModel(convId string) string {
	return resolveCollabModel(h.app, h.app.loadSettings(), h.mainConv)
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
		return false, markStartFailed(m, mainConv, agentId, fmt.Errorf("未配置 API 密钥,请先在设置中填写"))
	}
	baseURL := apiBaseURL(cfg)
	model := resolveCollabModel(a, cfg, mainConv)
	if model == "" {
		return false, markStartFailed(m, mainConv, agentId, fmt.Errorf("未配置模型,请先在设置中添加"))
	}
	thinking := resolveCollabThinking(a, cfg, mainConv)
	ws, err := workspaceFor(mainConv)
	if err != nil {
		return false, markStartFailed(m, mainConv, agentId, err)
	}
	/* 抢运行权与取未读来信必须是同一步(见 claimRunWithInbox):先销账后抢权的话,
	 * 并发唤醒时输掉竞争的那次已把来信标为已读,内容却不会再进模型输入 → 静默丢信。
	 * 运行态先落,再由状态宣告「正在跑」:反过来的话中间有一个「status=running 但
	 * runStart=0」的窗口,等待方会把它当成「收尾丢了」(见 collab_wait.go 的 collabAgentStalled)。 */
	msgs, claim := m.claimRunWithInbox(mainConv, agentId, "开始分析")
	switch claim {
	case collabClaimOK:
	case collabClaimRunning:
		return true, nil // 别人已经把它唤起来了:本轮来信归那一轮
	case collabClaimStopped:
		return false, fmt.Errorf("协同 agent %s 已销毁", v.Name)
	case collabClaimDone:
		return false, fmt.Errorf("协同 agent %s 已上报完成", v.Name)
	case collabClaimMissing:
		return false, fmt.Errorf("没有这个协同 agent")
	default: // collabClaimNoContent:没有可跑的内容,状态与信箱都没动
		return false, nil
	}
	// 本轮输入:取走的来信优先;没有来信说明这是首轮(Turns 为空),用派单原话
	prompt := renderCollabInbox(m, mainConv, msgs)
	if prompt == "" {
		prompt = v.Task
	}
	// 兜底:信箱与派单原话都空(正常路径到不了)→ 撤销这次抢占,按收尾路径把
	// 运行态还回去,返回原语义的 (false, nil),不让它卡在 running 上
	if strings.TrimSpace(prompt) == "" {
		m.releaseRunClaim(mainConv, agentId, v.Status, v.LastLine)
		return false, nil
	}
	m.setModelName(mainConv, agentId, model)
	// 「每次请求都要留下痕迹」:面板的过程页从这里开始一条
	m.logLine(mainConv, agentId, collabLogStart,
		fmt.Sprintf("第 %d 轮开始 · 模型 %s · 思考 %s", v.Rounds+1, model, collabThinkingText(thinking)))
	m.addTurn(mainConv, agentId, "user", prompt)
	safeGo("协同 agent 运行:"+v.Name, func() { a.collabRun(mainConv, v, prompt, cfg, ws, baseURL, apiKey, model, thinking) })
	return true, nil
}

// markStartFailed 启动失败时把 agent 落到 error 并带回原错误。
//
// 不落 error 的话它会停在 idle(「待命」):主对话 agent_wait 时看不到任何失败信号,
// 只能等满上限 —— 用户实测的「子 agent 一失败,主对话就卡死在那儿」有一半是这里:
// 它甚至没跑起来(缺密钥/缺模型/工作区出错),而状态看起来只是「还没开始」。
func markStartFailed(m *collabManager, mainConv, agentId string, err error) error {
	if m == nil || err == nil {
		return err
	}
	if v, ok := m.get(mainConv, agentId); ok && !collabTerminal(v.Status) {
		m.setStatus(mainConv, agentId, collabStatusError, "启动失败:"+collabClip(err.Error(), 160))
	}
	return err
}

// collabRun 在后台跑一轮:调引擎、收事件、收尾(状态 + 正文入史 + 有新来信则再唤醒)。
func (a *App) collabRun(mainConv string, v collabAgentView, prompt string, cfg Settings, ws, baseURL, apiKey, model, thinking string) {
	m := a.CollabManager()
	requestId := fmt.Sprintf("collab-%s-%d", v.ID, time.Now().UnixNano())
	host := &collabHost{app: a, mainConv: mainConv, agentId: v.ID}
	m.bindRun(mainConv, v.ID, requestId, func() { a.engine.Stop(requestId) })

	// 兜底收口:无论正常返回、提前 return 还是 panic,都必须把本轮运行态收掉并把
	// 状态改出 running。否则面板上那张卡片永远转圈,而 agent_wait 会以为「它还在跑」
	// 一直等下去 —— 用户报的「子 agent 失败后主对话永远阻塞」里,最难查的就是这条。
	// closed 一旦为真就说明正常路径已经收过口(含「有新来信立刻再唤醒」),不能再插手改写状态。
	closed := false
	defer func() {
		if closed {
			return
		}
		m.endRun(mainConv, v.ID, "")
		if cur, ok := m.get(mainConv, v.ID); ok && cur.Status == collabStatusRunning {
			if m.setStatus(mainConv, v.ID, collabStatusError, "运行中断:内部错误(可用 agent_retry 让它从中断处继续)") {
				a.emitCollab(CollabEvent{ConvId: mainConv, AgentId: v.ID, Kind: "status",
					Status: collabStatusError, Text: "运行中断:内部错误"})
			}
		}
	}()

	/* 启动与销毁赛跑:bindRun 之前就被 stop 的话,cancel 可能指向未注册的请求
	 * (引擎侧有 Stop 闩锁兜底),这里在调引擎前再按状态确认一次,已销毁直接收手。 */
	if cur, ok := m.get(mainConv, v.ID); !ok || cur.Status == collabStatusStopped {
		closed = true
		return
	}

	req := agent.StreamRequest{
		ConvId:    v.ID,
		RequestId: requestId,
		Model:     model,
		Prompt:    prompt,
		History:   collabHistory(v.Turns),
		Thinking:  thinking,
	}
	a.engine.RunWith(host, req, cfg.agentConfig(), ws, baseURL, apiKey, model)

	host.mu.Lock()
	answer, errText := host.answer, host.err
	host.mu.Unlock()

	// 无论成功、失败还是被销毁,都要收掉本轮运行态(面板上的「已跑 Ns」与正文尾部)
	elapsed := m.endRun(mainConv, v.ID, answer)
	closed = true

	cur, ok := m.get(mainConv, v.ID)
	if !ok || cur.Status == collabStatusStopped {
		return // 用户已销毁:状态不再改写
	}
	// 轮次计数在「正常跑完一轮」时 +1(事件 agent_wait event=round = 跑完一轮):
	// 之前放在 collabStart 起点,导致等待方在轮次刚开始时就命中、真正跑完时反而不命中。
	if strings.TrimSpace(errText) == "" {
		m.addRound(mainConv, v.ID)
	}
	if strings.TrimSpace(answer) != "" {
		m.addTurn(mainConv, v.ID, "assistant", answer)
	}
	if cur.Status != collabStatusDone {
		status, line := collabStatusIdle, "本轮结束,等待新消息"
		if errText != "" {
			status, line = collabStatusError, "运行失败:"+collabClip(errText, 160)
		}
		if m.setStatus(mainConv, v.ID, status, line) {
			m.logLine(mainConv, v.ID, collabLogStatus,
				fmt.Sprintf("收尾 · 用时 %.1fs · 累计 %.1fs · 状态:%s", float64(elapsed)/1000,
					float64(cur.ElapsedMs)/1000, collabStatusText(status)))
			a.emitCollab(CollabEvent{ConvId: mainConv, AgentId: v.ID, Kind: "status", Status: status, Text: line})
		}
	}
	// 收尾时又有新来信(await 期间主对话发的,或本轮未消费的引导)→ 立刻再跑一轮
	if cur2, ok := m.get(mainConv, v.ID); ok && cur2.Status != collabStatusStopped && m.hasUnread(mainConv, v.ID) {
		_, _ = a.collabStart(mainConv, v.ID)
	}
}

// CollabStart 启动/唤醒一个协同 agent(供工具层经接口调用,见 collab_tools.go 的 collabRunner)。
func (a *App) CollabStart(mainConv, agentId string) (bool, error) {
	return a.collabStart(mainConv, agentId)
}

// resolveCollabModel 协同 agent 本轮用的模型:设置里指定了专用协同模型就用它,
// 否则跟随主对话当前模型(主对话切模型后下一次唤醒/下一轮请求即跟随)。
func resolveCollabModel(a *App, cfg Settings, mainConv string) string {
	if m := strings.TrimSpace(cfg.CollabModel); m != "" {
		if r := resolveModel(m, cfg); r != "" {
			return r
		}
	}
	return resolveModel(a.CurrentModel(mainConv), cfg)
}

// resolveCollabThinking 协同 agent 本轮用的思考强度:设置里指定了就用它;否则跟随
// 主对话当前思考强度(StartStream / SetConversationThinking 记下的);都没有(还没发过
// 消息、ACP 等不下发思考的路径)回退「新对话默认思考强度」——与主对话新建时的口径一致。
func resolveCollabThinking(a *App, cfg Settings, mainConv string) string {
	if t := strings.TrimSpace(cfg.CollabThinking); t != "" {
		return t
	}
	if t := strings.TrimSpace(a.CurrentThinking(mainConv)); t != "" {
		return t
	}
	return strings.TrimSpace(cfg.DefaultThinking)
}

// collabThinkingText 过程日志里的思考强度说法(空 = 不下发思考参数)。
func collabThinkingText(level string) string {
	switch level {
	case "":
		return "默认"
	case agent.ThinkingOff:
		return "关闭"
	case agent.ThinkingLow:
		return "低"
	case agent.ThinkingMedium:
		return "中"
	case agent.ThinkingHigh:
		return "高"
	case agent.ThinkingXHigh:
		return "超高"
	case agent.ThinkingMax:
		return "最高"
	}
	return level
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
