package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"net/http"
	"runtime/debug"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

/* ================= Agent 引擎:模型工具调用循环 =================
 *
 * agent 模式下,模型可以调用工具(内置 + MCP),执行结果回填后再继续,
 * 直到模型给出最终回复。参考 reasonix:
 *   - 权限(permissions):只读工具默认放行;写工具按 permissionMode
 *     (auto 直接执行/ask 弹窗确认/yolo 全部放行);内置写工具受工作区所有权约束
 *   - 缓存(cache):system prompt 稳定前缀(agent 角色 + 工作区记忆 + skill 索引)
 *     字节不变,利于供应商侧 prompt-cache 命中
 *   - 记忆(memory):工作区 AGENTS.md / MEMORY.md 常驻 system prompt
 */

// agentCtxKey 工具执行上下文的键类型
type agentCtxKey string

const (
	// 单个工具执行上限(含 run_command 之外的 MCP/内置工具)
	agentToolTime = 300 * time.Second
)

// agentStreamIdleTime 流式响应空闲超时:从最后一次收到数据开始计时,超过该时长
// 无任何数据到达视为连接卡死,主动断开。正常思考/输出 token 会持续到达
// (如 DeepSeek reasoner 思考逐 token 流出),不会触发;该超时替代原 http.Client
// 总时长超时(总时长从请求发出起算,思考较久会误断流)。包级变量便于测试覆盖。
var agentStreamIdleTime = 180 * time.Second

/* ---------------- 权限 ---------------- */

// permissionDecide 权限决策:是否允许执行指定工具。
// 只读工具直接放行;AlwaysAsk 工具(如 run_command)在 auto/ask 模式必须用户确认,
// yolo 模式下改由命令级风险分类器决定(仅高危命令确认,见 command_policy.go,
// 调用处 runCommandYoloSkipConfirm 处理放行);
// 其余写工具按全局模式:yolo 放行、auto 放行(内置写工具由 handler 内的
// 工作区所有权校验兜底)、ask 需要用户确认。cfg.ToolPermissions 可对单个
// 工具覆盖 auto/ask(工具 tab 的「权限」下拉),单工具 ask 覆盖优先于全局
// yolo(该工具仍需确认)。
func (a *App) permissionDecide(tool *Tool, cfg Settings, callId string) (bool, string) {
	if tool.ReadOnly {
		return true, ""
	}
	if tool.AlwaysAsk {
		// 危险工具(如 run_command):auto/ask 一律确认;yolo 模式下命令级
		// 风险决策(低危放行)在 agent 循环调用处(runCommandYoloSkipConfirm)处理
		if a.toolAskConfirmed(callId) {
			return true, ""
		}
		return false, "always"
	}
	mode := cfg.PermissionMode
	if pv, ok := cfg.ToolPermissions[tool.Name]; ok {
		mode = pv // 单工具覆盖(仅 auto/ask)
	}
	switch mode {
	case "yolo":
		return true, ""
	case "ask":
		if a.toolAskConfirmed(callId) {
			return true, ""
		}
		return false, "ask"
	default: // auto
		return true, ""
	}
}

/* ---------------- ask 确认流 ---------------- */

type toolAskEntry struct {
	ch chan bool
}

func (a *App) toolAskConfirmed(callId string) bool {
	a.toolAskMu.Lock()
	defer a.toolAskMu.Unlock()
	if e, ok := a.toolAskMap[callId]; ok {
		close(e.ch)
		delete(a.toolAskMap, callId)
		return true
	}
	return false
}

// requestToolAsk 发起一次用户确认(仅 ask 模式):发事件并阻塞等待前端
// AnswerToolAsk。取消或超时视为拒绝。
func (a *App) requestToolAsk(ctx context.Context, ev StreamEvent, toolName string, args string) bool {
	ch := make(chan bool, 1)
	a.toolAskMu.Lock()
	a.toolAskMap[ev.CallId] = &toolAskEntry{ch: ch}
	a.toolAskMu.Unlock()
	defer func() {
		a.toolAskMu.Lock()
		delete(a.toolAskMap, ev.CallId)
		a.toolAskMu.Unlock()
	}()
	a.emitStream(StreamEvent{
		Kind: "tool_ask", ConvId: ev.ConvId, RequestId: ev.RequestId,
		CallId: ev.CallId, Tool: toolName, ToolLabel: mcpToolLabel(toolName), Args: args,
	})
	select {
	case allow := <-ch:
		return allow
	case <-ctx.Done():
		return false
	case <-time.After(10 * time.Minute):
		return false
	}
}

// AnswerToolAsk 前端对工具调用的确认结果
func (a *App) AnswerToolAsk(callId string, allow bool) {
	a.toolAskMu.Lock()
	e, ok := a.toolAskMap[callId]
	if ok {
		delete(a.toolAskMap, callId)
	}
	a.toolAskMu.Unlock()
	if ok {
		e.ch <- allow
	}
}

/* ---------------- 表单提问流(ask_user) ---------------- */

type formEntry struct {
	ch chan string
}

// requestForm 发起一次用户表单提问:发 tool_form 事件并阻塞等待前端 AnswerForm。
// 取消或超时视为失败。
func (a *App) requestForm(ctx context.Context, convId, requestId, callId, formJSON string) (string, error) {
	ch := make(chan string, 1)
	a.formMu.Lock()
	a.formMap[callId] = &formEntry{ch: ch}
	a.formMu.Unlock()
	defer func() {
		a.formMu.Lock()
		delete(a.formMap, callId)
		a.formMu.Unlock()
	}()
	a.emitStream(StreamEvent{
		Kind: "tool_form", ConvId: convId, RequestId: requestId,
		CallId: callId, Tool: "ask_user", Args: formJSON,
	})
	select {
	case answers := <-ch:
		return answers, nil
	case <-ctx.Done():
		return "", fmt.Errorf("用户取消了表单填写")
	case <-time.After(10 * time.Minute):
		return "", fmt.Errorf("用户未在限定时间内填写表单")
	}
}

// AnswerForm 前端对表单的提交结果(answers 为可读化回答文本)
func (a *App) AnswerForm(callId string, answers string) {
	a.formMu.Lock()
	e, ok := a.formMap[callId]
	if ok {
		delete(a.formMap, callId)
	}
	a.formMu.Unlock()
	if ok {
		e.ch <- answers
	}
}

/* ---------------- 上下文构建 ---------------- */

// buildAgentSystem 构建 agent 模式 system prompt(稳定前缀,利于缓存)。
// 对话自身即 agent:无独立 agent 定义,工具开关只影响工具 schema 暴露。
func buildAgentSystem(cfg Settings, ws string) string {
	var sb strings.Builder
	sb.WriteString("你是 Bee，一只忙碌又专业的小蜜蜂对话助手！\n")
	if ws != "" {
		sb.WriteString("- 当前工作区: " + ws + "\n")
		sb.WriteString("- 你拥有工作区的所有权限，请记得在文件更新后把他们展示出来！\n")
	}
	lang := strings.TrimSpace(cfg.Language)
	if lang == "" {
		lang = "中文"
	}
	sb.WriteString("- 请始终使用「" + lang + "」回复。\n\n")
	// 全局记忆(所有对话共享)在前,工作区记忆在后(更具体)
	if g := globalMemoryText(); strings.TrimSpace(g) != "" {
		sb.WriteString("## 全局记忆\n")
		sb.WriteString(strings.TrimSpace(g))
		sb.WriteString("\n\n")
	}
	if mem := workspaceMemory(ws); mem != "" {
		sb.WriteString(mem)
		sb.WriteString("\n\n")
	}
	if idx := skillIndexText(cfg, ws); idx != "" {
		sb.WriteString(idx)
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}

// buildAgentMessages 组装 agent 请求消息序列:
// [摘要块(若有)] + [未覆盖历史(跳过 compactedCount 条)] + [当前 prompt],
// 末尾整体合并相邻 user 消息(摘要块与首条历史 user、连续 user 等),
// 保证发给模型的序列 user/assistant 交替。
// 截断只在这里做一次(前端全量传 history + compactedCount,不得再在前端 slice,
// 否则双重截断会多丢 compactedCount 条历史);空消息跳过。
func buildAgentMessages(history []ChatMsg, compactedSummary string, compactedCount int, prompt string) []map[string]any {
	if compactedCount > 0 {
		if compactedCount >= len(history) {
			history = nil
		} else {
			history = history[compactedCount:]
		}
	}
	messages := make([]map[string]any, 0, len(history)+4)
	if strings.TrimSpace(compactedSummary) != "" {
		messages = append(messages, map[string]any{"role": "user", "content": summaryMsgPrefix + "\n" + compactedSummary})
	}
	for _, m := range history {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		messages = append(messages, map[string]any{"role": m.Role, "content": m.Content})
	}
	messages = append(messages, map[string]any{"role": "user", "content": prompt})
	return mergeAdjacentUsers(messages)
}

/* ---------------- 非流式带工具调用 ---------------- */

type llmToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type llmResp struct {
	Content   string        `json:"content"`
	Reasoning string        `json:"reasoning"`
	ToolCalls []llmToolCall `json:"toolCalls"`
	Usage     Usage         `json:"usage"`
}

/* ---------------- 工具执行与分发 ---------------- */

// executeTool 执行一个工具调用(内置或 MCP),返回结果文本。
func (a *App) executeTool(ctx context.Context, name string, args json.RawMessage) (result string, err error) {
	/* panic 兜底:任何工具实现的运行时异常都转为错误返回,保证 tool_result
	 * 一定发回前端——否则步骤会永远停在"执行中"(转圈),且进程级 panic 更会拖垮整个应用 */
	defer func() {
		if r := recover(); r != nil {
			log.Printf("工具 %s 执行 panic: %v\n%s", name, r, debug.Stack())
			result = ""
			err = fmt.Errorf("工具 %s 执行异常: %v", name, r)
		}
	}()
	if isMCPTool(name) {
		return a.callMCPTool(ctx, name, args)
	}
	tool := findBuiltinTool(name)
	if tool == nil {
		return "", fmt.Errorf("未知工具: %s", name)
	}
	return tool.Handler(ctx, args)
}

/* ---------------- agent 主循环 ---------------- */

// runAgent 执行一轮 agent 对话(工具调用循环),通过 chat:stream 事件推送过程。
// 对话自身即 agent,无独立 agent 定义;结束时发 done(带最终回复与用量)或 error。
func (a *App) runAgent(req StreamRequest, cfg Settings, baseURL, apiKey, model string) {
	// 工作区
	ws, err := workspaceFor(req.ConvId)
	if err != nil {
		ws = ""
	}

	// 组装工具 schema:内置 + MCP(已连接),过滤禁用的工具
	disabled := map[string]bool{}
	for _, d := range cfg.DisabledTools {
		disabled[strings.TrimSpace(d)] = true
	}
	tools := make([]map[string]any, 0)
	for _, t := range builtinToolSchemas() {
		if name, _ := t["function"].(map[string]any)["name"].(string); disabled[name] {
			continue
		}
		tools = append(tools, t)
	}
	for _, t := range a.mcpToolSchemas() {
		if name, _ := t["function"].(map[string]any)["name"].(string); disabled[name] {
			continue
		}
		tools = append(tools, t)
	}

	// 会话取消(先建:工具执行上下文也挂在此 cancel 下,StopStream 可中断正在执行的工具)
	// a.ctx 在 Wails startup 时注入;防御性兜底:未注入时退回 Background,避免 nil panic
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	a.mu.Lock()
	a.streams[req.RequestId] = cancel
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.streams, req.RequestId)
		a.mu.Unlock()
	}()

	// 上下文
	system := buildAgentSystem(cfg, ws)
	actx := context.WithValue(ctx, agentCtxKey("workspace"), ws)
	actx = context.WithValue(actx, agentCtxKey("app"), a)
	actx = context.WithValue(actx, agentCtxKey("convId"), req.ConvId)
	actx = context.WithValue(actx, agentCtxKey("changedFiles"), &[]string{}) // 本次写操作变更的文件

	// 消息序列:早期对话已被压缩为摘要时直接复用(前端 compacted 回传),
	// 用摘要替换已覆盖的前段历史,避免每轮重复压缩同样的旧内容(A1)。
	// 注意:截断只在这里做一次(前端全量传 history + compactedCount,见
	// buildAgentMessages),两端不能重复 slice,否则会多丢 compactedCount 条历史。
	messages := buildAgentMessages(req.History, req.CompactedSummary, req.CompactedCount, req.Prompt)

	// 工具调用轮数不设上限(由模型自行决定何时结束),疑似死循环由循环检测兜底:
	// 相同「工具名+参数指纹」出现 loopRepeatTimes 次、或连续多轮调用相同工具名
	// 列表(见下方 loopFreq / prevToolNames)时弹窗询问用户是否继续。

	// 上下文预算:前端解析模型上下文窗口(auto 按模型表匹配)后传入;0 = 兜底默认
	ctxLimit := req.MaxContextTokens
	if ctxLimit <= 0 {
		ctxLimit = defaultContextTokens
	}

	var totalUsage Usage
	start := time.Now()
	var firstResp time.Time // 首个内容/工具增量时刻(首字延迟统计)

	// 累积所有轮次的正文输出(每轮独立 text 段;最终 done 发送全文拼接,
	// 段间用 --- 分割线分隔,便于持久化与历史兼容)
	var textParts []string
	var thinkParts []string
	// 段状态跟踪:当前打开的 think/text 段(用于段事件边界判断)
	lastThinkSeg := ""
	hasOpenThink := false
	lastTextSeg := ""
	hasOpenText := false
	// 记录首个响应时刻:首个正文/思考/工具增量(首字延迟 = firstMs)
	markFirstResp := func() {
		if firstResp.IsZero() {
			firstResp = time.Now()
		}
	}

	// 循环检测:记录每轮的"工具调用指纹"(工具名+参数摘要拼接),
	// 相同指纹出现 loopRepeatTimes 次即视为疑似循环,弹窗让用户决定。
	loopFreq := map[string]int{}
	loopAlerted := map[string]bool{}

	// 弱循环检测状态:连续多轮调用相同的工具名列表(参数可能变化,指纹检测逃逸的补充)
	var prevToolNames []string
	sameToolStreak := 0
	weakAlerted := false

	for round := 0; ; round++ {
		if ctx.Err() != nil {
			return // 用户停止
		}
		// 每轮工具调用前闭合正文段(工具占位紧跟正文,符合"不着急闭合正文"的语义)
		closeTextSeg := func() {
			if hasOpenText {
				a.emitStream(StreamEvent{Kind: "text_end", ConvId: req.ConvId, RequestId: req.RequestId, SegId: lastTextSeg, Round: round})
				hasOpenText = false
			}
		}
		// 上下文预算检查:每轮调用前估算一次(毫秒级);超过阈值才触发摘要压缩(低频)
		if est := estimateMessagesTokens(messages); est > int(float64(ctxLimit)*cfg.CompressThreshold/100) {
			if removed, covered, summary := a.compactMessages(ctx, req.ConvId, baseURL, apiKey, cfg, &messages, ctxLimit); removed > 0 {
				note := ",旧对话已摘要化"
				if summary == "" {
					note = "(摘要生成失败,旧消息已直接丢弃)"
				}
				a.emitStream(StreamEvent{Kind: "context_compacted", ConvId: req.ConvId, RequestId: req.RequestId,
					Content:      fmt.Sprintf("上下文已压缩:丢弃 %d 条旧消息%s", removed, note),
					Summary:      summary,
					CoveredCount: covered})
			}
		}
		resp, err := a.streamLLMWithTools(ctx, baseURL, apiKey, model, system, messages, tools, req.Thinking, cfg.Temperature, round,
			// 思考段:段 id 变化即新段(think_begin + 首个增量),其余为增量
			func(segId, delta string) {
				markFirstResp()
				if segId != lastThinkSeg {
					a.emitStream(StreamEvent{Kind: "think_begin", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Round: round})
					lastThinkSeg = segId
					hasOpenThink = true
				}
				a.emitStream(StreamEvent{Kind: "think_delta", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Delta: delta, Round: round})
			},
			// 思考段闭合:正文开始或本轮流结束
			func(segId string) {
				if hasOpenThink {
					a.emitStream(StreamEvent{Kind: "think_end", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Round: round})
					hasOpenThink = false
				}
			},
			// 正文段:段 id 变化即新段(text_begin + 首个增量)
			func(segId, delta string) {
				markFirstResp()
				if segId != lastTextSeg {
					a.emitStream(StreamEvent{Kind: "text_begin", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Round: round})
					lastTextSeg = segId
					hasOpenText = true
				}
				a.emitStream(StreamEvent{Kind: "text_delta", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Delta: delta, Round: round})
			},
			// 工具名在流中一出现即显示到工具条(转圈表示执行中)
			func(index int, name string) {
				markFirstResp()
				a.emitStream(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: fmt.Sprintf("stream-%d-%d", round, index), Tool: name, ToolLabel: mcpToolLabel(name), Round: round})
			},
		)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			a.emitStream(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: "模型调用失败:" + err.Error()})
			return
		}
		totalUsage.PromptTokens += resp.Usage.PromptTokens
		totalUsage.CompletionTokens += resp.Usage.CompletionTokens
		totalUsage.CacheHitTokens += resp.Usage.CacheHitTokens
		totalUsage.CacheMissTokens += resp.Usage.CacheMissTokens
		totalUsage.ReasoningTokens += resp.Usage.ReasoningTokens
		if resp.Content != "" {
			textParts = append(textParts, resp.Content)
		}
		if resp.Reasoning != "" {
			thinkParts = append(thinkParts, resp.Reasoning)
		}

		// 每轮工具调用结束(模型返回具体用量)立即上报本轮用量:前端据此实时累加
		// 会话统计、刷新上下文占用,不必等整个 agent 循环结束(一轮可能长达数分钟)。
		a.emitStream(StreamEvent{Kind: "usage", ConvId: req.ConvId, RequestId: req.RequestId, Usage: &resp.Usage})

		// 无工具调用 → 完成(段增量已通过段事件实时推送,这里闭合正文段后补发 done,
		// Content 为所有轮次累积输出,含 --- 分割线)
		if len(resp.ToolCalls) == 0 {
			closeTextSeg()
			content := strings.Join(textParts, "\n\n---\n\n")
			if strings.TrimSpace(content) == "" {
				content = "(模型未返回内容)"
			}
			// 变更文件展示:本次写工具修改过的文件以 show_files 附件形式排在回复末尾
			// (前端按 tool 段渲染附件,位置即段序末尾)
			if atts := attachChangedFiles(actx); len(atts) > 0 {
				callId := "stream-changed-files"
				a.emitStream(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: "show_files", Round: round})
				a.emitStream(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: "show_files",
					Result:      fmt.Sprintf("已修改 %d 个文件:%s", len(atts), strings.Join(attsNames(atts), "、")),
					Attachments: atts})
			}
			firstMs := int64(0)
			if !firstResp.IsZero() {
				firstMs = firstResp.Sub(start).Milliseconds()
			}
			a.emitStream(StreamEvent{
				Kind: "done", ConvId: req.ConvId, RequestId: req.RequestId,
				Content: content, ThinkContent: strings.Join(thinkParts, ""), Usage: &totalUsage,
				FirstMs: firstMs,
				TotalMs: time.Since(start).Milliseconds(),
			})
			return
		}
		// 本轮有工具调用:正文段先闭合,工具占位紧跟在正文之后
		closeTextSeg()

		// 组装 assistant 消息(带 tool_calls);DeepSeek 等 thinking 模型要求带 tools
		// 的后续请求完整回传 reasoning_content,否则 API 返回 400(见官方 Thinking Mode 文档)
		assistantMsg := map[string]any{"role": "assistant", "content": resp.Content}
		if resp.Reasoning != "" {
			assistantMsg["reasoning_content"] = resp.Reasoning
		}
		tcs := make([]llmToolCall, 0, len(resp.ToolCalls))
		for _, tc := range resp.ToolCalls {
			tcs = append(tcs, tc)
		}
		assistantMsg["tool_calls"] = tcs
		messages = append(messages, assistantMsg)

		// 逐个执行工具(事件 CallId 用 stream-<round>-<idx> 与流中上报的工具名对应;
		// 发给模型的 tool_call_id 用真实 tc.ID)
		for idx, tc := range resp.ToolCalls {
			if ctx.Err() != nil {
				return
			}
			callId := fmt.Sprintf("stream-%d-%d", round, idx)
			toolName := tc.Function.Name
			argsRaw := json.RawMessage(tc.Function.Arguments)
			if len(argsRaw) == 0 || string(argsRaw) == "null" {
				argsRaw = json.RawMessage("{}")
			}

			// 权限
			tool := findBuiltinTool(toolName)
			if tool == nil && isMCPTool(toolName) {
				tool = &Tool{Name: toolName, Description: "MCP 工具", ReadOnly: a.mcpToolReadOnly(toolName)}
			}
			if tool == nil {
				// 未知工具:反馈给模型(先发 tool_begin 让前端展示该步骤)
				a.emitStream(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Args: tc.Function.Arguments, Round: round})
				a.emitStream(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Error: "未知工具"})
				messages = append(messages, map[string]any{
					"role": "tool", "tool_call_id": tc.ID, "content": "错误:未知工具 " + toolName,
				})
				continue
			}
			// 禁用工具检查
			if disabled[toolName] {
				a.emitStream(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Args: tc.Function.Arguments, Round: round})
				a.emitStream(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Error: "工具已被禁用"})
				messages = append(messages, map[string]any{
					"role": "tool", "tool_call_id": tc.ID, "content": "错误:工具 " + toolName + " 已被禁用,请勿调用",
				})
				continue
			}
			allowed, why := a.permissionDecide(tool, cfg, callId)
			if !allowed && (why == "ask" || why == "always") {
				// run_command 命令级风险:yolo 模式下仅高危命令仍需确认(危险模式
				// 识别),低危命令直接放行;auto / ask 模式保持全部确认。
				if runCommandYoloSkipConfirm(cfg, tool, argsRaw, ctxWorkspace(actx)) {
					allowed = true
				} else {
					a.emitStream(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
						CallId: callId, Tool: toolName, ToolLabel: mcpToolLabel(toolName), Args: tc.Function.Arguments, Round: round})
					allowed = a.requestToolAsk(ctx, StreamEvent{
						Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId, CallId: callId,
					}, toolName, tc.Function.Arguments)
				}
			}
			if !allowed {
				a.emitStream(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Error: "用户拒绝"})
				messages = append(messages, map[string]any{
					"role": "tool", "tool_call_id": tc.ID, "content": "错误:用户拒绝了该工具调用",
				})
				continue
			}

			// 执行(tool_begin 幂等:流中已上报工具名,这里补全参数;前端合并保留 running 状态)
			a.emitStream(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
				CallId: callId, Tool: toolName, ToolLabel: mcpToolLabel(toolName), Args: tc.Function.Arguments, Round: round})
			// 执行。run_command 自带超时(最长 30 分钟),agent 层不额外套 300s
			// 硬超时(否则超过 5 分钟的编译/测试命令会被提前砍掉);其余工具统一兜底。
			toolCtx := actx
			tCancel := func() {}
			if toolName != "run_command" {
				toolCtx, tCancel = context.WithTimeout(actx, agentToolTime)
			}
			// 注入工具调用上下文(ask_user 发表单/阻塞需要 callId、requestId)
			toolCtx = context.WithValue(toolCtx, agentCtxKey("callId"), callId)
			toolCtx = context.WithValue(toolCtx, agentCtxKey("requestId"), req.RequestId)
			result, err := a.executeTool(toolCtx, toolName, argsRaw)
			tCancel()

			ev := StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
				CallId: callId, Tool: toolName, ToolLabel: mcpToolLabel(toolName), Result: result, Round: round}
			if err != nil {
				ev.Error = err.Error()
				ev.Result = "错误: " + err.Error()
			}
			a.emitStream(ev)
			// 回填给模型的工具结果:价值分级 + 落盘 + 预览(见 context.go);
			// 失败时把错误信息并入结果再走分级;前端展示仍用完整 ev.Result
			feedText := result
			if ev.Error != "" {
				feedText = ev.Result
			}
			feedContent, _ := a.feedResult(req.ConvId, toolName, argsRaw, feedText, err)
			messages = append(messages, map[string]any{
				"role": "tool", "tool_call_id": tc.ID, "content": feedContent,
			})
		}

		// 循环检测:本轮工具调用指纹(工具名+参数摘要)重复出现即弹窗让用户决定
		if fp := toolRoundFingerprint(resp.ToolCalls); fp != "" {
			loopFreq[fp]++
			if loopFreq[fp] >= loopRepeatTimes && !loopAlerted[fp] {
				loopAlerted[fp] = true
				if !a.requestLoopAsk(ctx, req, fp) {
					a.emitStream(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId,
						Error: "检测到工具调用循环,已停止"})
					return
				}
				// 用户选择继续 → 重置计数,避免同一指纹反复弹窗
				loopFreq[fp] = 0
			}
		}

		// 弱循环检测:连续多轮调用相同的工具名列表(参数可能变化,指纹检测可能逃逸)
		curNames := toolNamesOf(resp.ToolCalls)
		if sameToolNames(prevToolNames, curNames) {
			sameToolStreak++
		} else {
			sameToolStreak = 0
		}
		if sameToolStreak >= weakLoopRepeatTimes && !weakAlerted {
			weakAlerted = true
			if !a.requestLoopAsk(ctx, req, fmt.Sprintf("连续 %d 轮调用相同的工具,疑似循环", weakLoopRepeatTimes)) {
				a.emitStream(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId,
					Error: "检测到工具调用循环,已停止"})
				return
			}
			sameToolStreak = 0
		}
		prevToolNames = curNames
	}
}

// loopRepeatTimes 相同工具调用指纹出现多少次即判定为疑似循环
const loopRepeatTimes = 3

// toolRoundFingerprint 计算一轮工具调用的指纹(工具名+参数哈希),用于循环检测
func toolRoundFingerprint(calls []llmToolCall) string {
	if len(calls) == 0 {
		return ""
	}
	var b strings.Builder
	for _, tc := range calls {
		b.WriteString(tc.Function.Name)
		b.WriteByte('(')
		h := fnv.New32a()
		_, _ = h.Write([]byte(tc.Function.Arguments))
		fmt.Fprintf(&b, "%x", h.Sum32())
		b.WriteString(");")
	}
	return b.String()
}

// toolNamesOf 提取一轮调用的工具名列表(顺序敏感)
func toolNamesOf(calls []llmToolCall) []string {
	out := make([]string, 0, len(calls))
	for _, tc := range calls {
		out = append(out, tc.Function.Name)
	}
	return out
}

// sameToolNames 判断两轮工具名列表是否完全相同
func sameToolNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// requestLoopAsk 检测到疑似循环时弹窗询问用户是否继续;返回 true=继续, false=结束
func (a *App) requestLoopAsk(ctx context.Context, req StreamRequest, detail string) bool {
	ch := make(chan bool, 1)
	a.loopAskMu.Lock()
	a.loopAskMap[req.RequestId] = ch
	a.loopAskMu.Unlock()
	defer func() {
		a.loopAskMu.Lock()
		delete(a.loopAskMap, req.RequestId)
		a.loopAskMu.Unlock()
	}()
	a.emitStream(StreamEvent{Kind: "loop_detected", ConvId: req.ConvId, RequestId: req.RequestId,
		Content: detail})
	select {
	case cont := <-ch:
		return cont
	case <-ctx.Done():
		return false
	case <-time.After(10 * time.Minute):
		return false
	}
}

// AnswerLoop 前端对循环检测的应答:continueLoop=true 继续执行, false 结束对话
func (a *App) AnswerLoop(requestId string, continueLoop bool) {
	a.loopAskMu.Lock()
	ch, ok := a.loopAskMap[requestId]
	if ok {
		delete(a.loopAskMap, requestId)
	}
	a.loopAskMu.Unlock()
	if ok {
		ch <- continueLoop
	}
}

// streamLLMWithTools 流式调用(stream:true),通过回调实时推送思考/正文段增量,
// 同时累积解析 tool_calls 增量(按 index 归组拼接 arguments)。
// 段语义:思考段与正文段顺序忠实反映到达顺序——正常模型先出思考后出正文;
// 若正文开始后又收到思考增量(异常交错),保留内容并新建思考段追加,不丢数据;
// 段 id 由本函数生成(think-<round>-<n> / text-<round>),回调首个增量即代表段创建。
// 工具名在流中首次出现时即通过 onToolStart 上报(前端可立即显示工具名与转圈动画);
// 流结束后返回完整 content、reasoning、tool_calls 与 usage。
func (a *App) streamLLMWithTools(ctx context.Context, baseURL, apiKey, model, system string,
	messages []map[string]any, tools []map[string]any, thinking string, temperature float64, round int,
	onThinkDelta func(segId, delta string), onThinkEnd func(segId string),
	onTextDelta func(segId, delta string), onToolStart func(index int, name string)) (*llmResp, error) {

	body := map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   true,
	}
	if strings.TrimSpace(system) != "" {
		body["messages"] = append([]map[string]any{{"role": "system", "content": system}}, messages...)
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	// 输出上限不设硬性限制:由模型按内容自行决定输出长度
	// (不再注入 max_tokens / max_completion_tokens)
	/* 温度:仅当用户显式调整(≠默认 0.7)时才注入,保持默认行为与升级前一致
	 * (不附加参数),避免推理模型 / 第三方网关拒绝 temperature 参数。 */
	if temperature >= 0 && temperature != defaultTemperature {
		body["temperature"] = temperature
	}
	if tp := thinkingParamFor(model, thinking); tp != nil {
		for k, v := range tp {
			body[k] = v
		}
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	client := a.llmHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(data), 300))
	}

	// tool_calls 增量累积:index -> 累积器
	type tcAcc struct {
		ID, Name, Args string
	}
	tcMap := map[int]*tcAcc{}

	var fullContent, fullReasoning strings.Builder
	var usage Usage
	// 段状态:当前打开的思考/正文段 id(段序忠实反映到达顺序,思考增量不丢弃)
	thinkSeg := ""
	textSeg := ""
	thinkN := 0
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	// 流空闲超时:从最后一次收到数据开始计时,超过 agentStreamIdleTime 无任何
	// 数据即断开(思考停顿/连接假死不再无限挂起);正常长思考(思考 token 持续
	// 到达)不受总时长限制。实现:后台 timer 每次读到数据重置,到期关闭响应体
	// 中断阻塞中的读取,并标记空闲超时以便区分正常结束/用户取消。
	var idleTimedOut atomic.Bool
	idleTimer := time.NewTimer(agentStreamIdleTime)
	defer idleTimer.Stop()
	idleDone := make(chan struct{})
	defer close(idleDone)
	go func() {
		select {
		case <-idleTimer.C:
			idleTimedOut.Store(true)
			resp.Body.Close() // 中断 scanner.Scan()
		case <-idleDone:
		}
	}()
	feedIdleTimer := func() {
		if !idleTimer.Stop() {
			select {
			case <-idleTimer.C: // 已到期:排空
			default:
			}
		}
		idleTimer.Reset(agentStreamIdleTime)
	}
	feedIdleTimer()
	for scanner.Scan() {
		feedIdleTimer() // 收到一行后重置,超时从这一刻重新计算
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens            int `json:"prompt_tokens"`
				CompletionTokens        int `json:"completion_tokens"`
				PromptCacheHitTokens    int `json:"prompt_cache_hit_tokens"`
				PromptCacheMissTokens   int `json:"prompt_cache_miss_tokens"`
				CacheHitTokens          int `json:"cache_hit_tokens"`
				CacheMissTokens         int `json:"cache_miss_tokens"`
				ReasoningTokens         int `json:"reasoning_tokens"`
				CompletionTokensDetails *struct {
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Usage != nil {
			hit, miss := chunk.Usage.PromptCacheHitTokens, chunk.Usage.PromptCacheMissTokens
			if hit == 0 && miss == 0 {
				hit, miss = chunk.Usage.CacheHitTokens, chunk.Usage.CacheMissTokens
			}
			// 思考 token:顶层 reasoning_tokens 或
			// completion_tokens_details.reasoning_tokens 均可
			reasoning := chunk.Usage.ReasoningTokens
			if reasoning == 0 && chunk.Usage.CompletionTokensDetails != nil {
				reasoning = chunk.Usage.CompletionTokensDetails.ReasoningTokens
			}
			usage = Usage{
				PromptTokens:     chunk.Usage.PromptTokens,
				CompletionTokens: chunk.Usage.CompletionTokens,
				CacheHitTokens:   hit,
				CacheMissTokens:  miss,
				ReasoningTokens:  reasoning,
			}
		}
		for _, ch := range chunk.Choices {
			d := ch.Delta
			if d.Content != "" {
				fullContent.WriteString(d.Content)
				if textSeg == "" {
					// 正文首增量:闭合思考段,创建正文段(思考必在正文前)
					if thinkSeg != "" && onThinkEnd != nil {
						onThinkEnd(thinkSeg)
						thinkSeg = ""
					}
					textSeg = fmt.Sprintf("text-%d", round)
				}
				if onTextDelta != nil {
					onTextDelta(textSeg, d.Content)
				}
			}
			if d.Reasoning != "" {
				// 思考增量始终保留:正文未开始时归入当前思考段;正文已开始
				// (异常交错,如先出正文后补思考)则新建思考段追加,段序列忠实
				// 反映到达顺序,不丢内容
				fullReasoning.WriteString(d.Reasoning)
				if thinkSeg == "" {
					thinkN++
					thinkSeg = fmt.Sprintf("think-%d-%d", round, thinkN)
				}
				if onThinkDelta != nil {
					onThinkDelta(thinkSeg, d.Reasoning)
				}
			}
			for _, tc := range d.ToolCalls {
				acc := tcMap[tc.Index]
				if acc == nil {
					acc = &tcAcc{}
					tcMap[tc.Index] = acc
				}
				if tc.ID != "" {
					acc.ID = tc.ID
				}
				if tc.Function.Name != "" && acc.Name == "" {
					acc.Name = tc.Function.Name
					// 工具名一到即上报(前端立即显示工具名 + 转圈动画)
					if onToolStart != nil {
						onToolStart(tc.Index, acc.Name)
					}
				}
				acc.Args += tc.Function.Arguments
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if idleTimedOut.Load() && ctx.Err() == nil {
			return nil, fmt.Errorf("模型响应空闲超时(%.0fs 无数据到达)", agentStreamIdleTime.Seconds())
		}
		return nil, err
	}
	// 流结束:若思考段仍开着(本轮只有思考无正文),闭合它
	if thinkSeg != "" && onThinkEnd != nil {
		onThinkEnd(thinkSeg)
		thinkSeg = ""
	}

	// 按 index 升序还原 tool_calls
	out := &llmResp{
		Content:   fullContent.String(),
		Reasoning: fullReasoning.String(),
		Usage:     usage,
	}
	indexes := make([]int, 0, len(tcMap))
	for idx := range tcMap {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)
	for _, idx := range indexes {
		acc := tcMap[idx]
		out.ToolCalls = append(out.ToolCalls, llmToolCall{
			ID:   acc.ID,
			Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{acc.Name, acc.Args},
		})
	}
	return out, nil
}
