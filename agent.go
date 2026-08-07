package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"sort"
	"strings"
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
	agentMaxRounds = 1000 // 工具循环兜底上限(不主动截断,循环检测替代;仅防极端失控)
	agentToolTime  = 300 * time.Second
)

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
		CallId: ev.CallId, Tool: toolName, Args: args,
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

/* ---------------- 上下文构建 ---------------- */

// buildAgentSystem 构建 agent 模式 system prompt(稳定前缀,利于缓存)。
// 对话自身即 agent:无独立 agent 定义,工具开关只影响工具 schema 暴露。
func buildAgentSystem(cfg Settings, ws string) string {
	var sb strings.Builder
	sb.WriteString("你是一个智能助手,可以通过工具读取/修改当前对话的工作区、执行命令、展示文件等。\n")
	sb.WriteString("## 环境\n")
	if ws != "" {
		sb.WriteString("- 当前对话工作区: " + ws + "\n")
		sb.WriteString("- 写入文件、执行命令等操作只允许在工作区内进行(工作区所有权)。\n")
	}
	sb.WriteString("- 你需要调用工具完成任务时,先 read/list 了解现状,再 write/run_command 修改。\n")
	sb.WriteString("- 展示文件用 show_files,执行命令必须给出用途与可能后果。\n")
	sb.WriteString("- 回复使用与用户相同的语言。\n\n")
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
func (a *App) executeTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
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

	// 消息序列
	messages := make([]map[string]any, 0, len(req.History)+4)
	for _, m := range req.History {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		messages = append(messages, map[string]any{"role": m.Role, "content": m.Content})
	}
	messages = append(messages, map[string]any{"role": "user", "content": req.Prompt})

	var totalUsage Usage
	start := time.Now()

	// 累积所有轮次的正文输出(轮次之间用 --- 分割线分隔,最终 done 发送全文,
	// 避免工具调用后前面轮次的输出被覆盖丢失)
	var allContent strings.Builder
	prevHadTools := false

	// 循环检测:记录每轮的"工具调用指纹"(工具名+参数摘要拼接),
	// 相同指纹出现 loopRepeatTimes 次即视为疑似循环,弹窗让用户决定。
	loopFreq := map[string]int{}
	loopAlerted := map[string]bool{}

	for round := 0; round < agentMaxRounds; round++ {
		if ctx.Err() != nil {
			return // 用户停止
		}
		// 上一轮调用了工具且已有累积输出 → 本轮首次出现文本时先插入分割线
		// (仅当本轮真的有文本时才插,避免连续工具调用轮产生多余分隔线)
		pendingSep := prevHadTools && allContent.Len() > 0
		resp, err := a.streamLLMWithTools(ctx, baseURL, apiKey, model, system, messages, tools, req.Thinking, cfg.Temperature,
			func(delta string) {
				if pendingSep {
					sep := "\n\n---\n\n"
					allContent.WriteString(sep)
					a.emitStream(StreamEvent{Kind: "chunk", ConvId: req.ConvId, RequestId: req.RequestId, Delta: sep})
					pendingSep = false
				}
				allContent.WriteString(delta)
				a.emitStream(StreamEvent{Kind: "chunk", ConvId: req.ConvId, RequestId: req.RequestId, Delta: delta})
			},
			func(delta string) {
				a.emitStream(StreamEvent{Kind: "chunk", ConvId: req.ConvId, RequestId: req.RequestId, ThinkDelta: delta})
			},
			// 工具名在流中一出现即显示到工具条(转圈表示执行中)
			func(index int, name string) {
				a.emitStream(StreamEvent{Kind: "tool_call", ConvId: req.ConvId, RequestId: req.RequestId,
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

		// 无工具调用 → 完成(正文/思考增量已通过 chunk 实时推送,这里补发 done,
		// Content 为所有轮次累积输出,含 --- 分割线)
		if len(resp.ToolCalls) == 0 {
			content := allContent.String()
			if strings.TrimSpace(content) == "" {
				content = "(模型未返回内容)"
			}
			a.emitStream(StreamEvent{
				Kind: "done", ConvId: req.ConvId, RequestId: req.RequestId,
				Content: content, Usage: &totalUsage,
				TotalMs: time.Since(start).Milliseconds(),
			})
			return
		}
		prevHadTools = true

		// 组装 assistant 消息(带 tool_calls)
		assistantMsg := map[string]any{"role": "assistant", "content": resp.Content}
		type tcForMsg struct {
			ID       string `json:"id"`
			Type     string `json:"type"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		}
		tcs := make([]tcForMsg, 0, len(resp.ToolCalls))
		for _, tc := range resp.ToolCalls {
			tcs = append(tcs, tcForMsg{ID: tc.ID, Type: "function", Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{tc.Function.Name, tc.Function.Arguments}})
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
				// 未知工具:反馈给模型(先发 tool_call 让前端展示该步骤)
				a.emitStream(StreamEvent{Kind: "tool_call", ConvId: req.ConvId, RequestId: req.RequestId,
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
				a.emitStream(StreamEvent{Kind: "tool_call", ConvId: req.ConvId, RequestId: req.RequestId,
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
					a.emitStream(StreamEvent{Kind: "tool_call", ConvId: req.ConvId, RequestId: req.RequestId,
						CallId: callId, Tool: toolName, ToolLabel: mcpToolLabel(toolName), Args: tc.Function.Arguments, Round: round})
					allowed = a.requestToolAsk(ctx, StreamEvent{
						Kind: "tool_call", ConvId: req.ConvId, RequestId: req.RequestId, CallId: callId,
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

			// 执行
			a.emitStream(StreamEvent{Kind: "tool_call", ConvId: req.ConvId, RequestId: req.RequestId,
				CallId: callId, Tool: toolName, Args: tc.Function.Arguments, Round: round})
			// 执行。run_command 自带超时(最长 30 分钟),agent 层不额外套 300s
			// 硬超时(否则超过 5 分钟的编译/测试命令会被提前砍掉);其余工具统一兜底。
			toolCtx := actx
			tCancel := func() {}
			if toolName != "run_command" {
				toolCtx, tCancel = context.WithTimeout(actx, agentToolTime)
			}
			result, err := a.executeTool(toolCtx, toolName, argsRaw)
			tCancel()

			ev := StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
				CallId: callId, Tool: toolName, ToolLabel: mcpToolLabel(toolName), Result: result, Round: round}
			if err != nil {
				ev.Error = err.Error()
				ev.Result = "错误: " + err.Error()
			}
			// 展示类工具(show_files)返回的附件信息挂到事件上,前端渲染在气泡末尾
			if toolName == "show_files" && ev.Error == "" {
				if atts, aerr := parseShowFilesResult(result, ws); aerr == nil {
					ev.Attachments = atts
				}
			}
			a.emitStream(ev)
			// 回填给模型的工具结果:失败时用带错误信息的完整结果,避免模型拿到空内容
			feedContent := result
			if ev.Error != "" {
				feedContent = ev.Result
			}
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
	}

	// 极端兜底(正常由循环检测拦下,此处仅防配置异常)
	a.emitStream(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId,
		Error: fmt.Sprintf("工具调用超过 %d 轮兜底上限,已停止", agentMaxRounds)})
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

// streamLLMWithTools 流式调用(stream:true),通过回调实时推送 content / 思考增量,
// 同时累积解析 tool_calls 增量(按 index 归组拼接 arguments);
// 工具名在流中首次出现时即通过 onToolStart 上报(前端可立即显示工具名与转圈动画);
// 流结束后返回完整 content、reasoning、tool_calls 与 usage。
func (a *App) streamLLMWithTools(ctx context.Context, baseURL, apiKey, model, system string,
	messages []map[string]any, tools []map[string]any, thinking bool, temperature float64,
	onContent, onThink func(delta string), onToolStart func(index int, name string)) (*llmResp, error) {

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
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for scanner.Scan() {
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
				PromptTokens          int `json:"prompt_tokens"`
				CompletionTokens      int `json:"completion_tokens"`
				PromptCacheHitTokens  int `json:"prompt_cache_hit_tokens"`
				PromptCacheMissTokens int `json:"prompt_cache_miss_tokens"`
				CacheHitTokens        int `json:"cache_hit_tokens"`
				CacheMissTokens       int `json:"cache_miss_tokens"`
				ReasoningTokens       int `json:"reasoning_tokens"`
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
				if onContent != nil {
					onContent(d.Content)
				}
			}
			if d.Reasoning != "" {
				fullReasoning.WriteString(d.Reasoning)
				if onThink != nil {
					onThink(d.Reasoning)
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
		return nil, err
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
