package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strings"
	"time"
)

/* ---------------- 引擎常量与循环检测 ---------------- */

const (
	// agentToolTime 单个工具执行上限(含 run_command 之外的 MCP/内置工具)。
	agentToolTime = 300 * time.Second
	// loopRepeatTimes 相同工具调用指纹出现多少次即判定为疑似循环。
	loopRepeatTimes = 3
	// weakLoopRepeatTimes 连续多少轮调用相同工具名列表判为疑似循环(参数可能变化)。
	weakLoopRepeatTimes = 8
	// autoContinueMax 回复被判定为异常中断后最多自动续跑的次数。
	autoContinueMax = 3
	// autoContinueMinText 触发 AI 异常结束判断所需的最短正文长度(rune 数;
	// 过短的回复无从判断,直接视为正常结束)。
	autoContinueMinText = 30
	// modelRetryMax 模型调用失败(网络错误/超时等)时同一轮的最大重试次数。
	modelRetryMax = 3
	// modelRetryBase 模型调用重试的基础退避时长(第 n 次等待 base*2^(n-1))。
	modelRetryBase = time.Second
)

// StreamIdleTime 流式响应空闲超时(包级变量便于测试覆盖)。
var StreamIdleTime = 180 * time.Second

// DecidePermission 权限决策:是否允许执行指定工具(返回允许、拒绝原因)。
// 只读工具直接放行;AlwaysAsk 工具(如 run_command)在 auto/ask 模式必须用户确认;
// 其余写工具按全局模式:yolo 放行、auto 放行、ask 需要确认;单工具覆盖
// (cfg.ToolPermissions)优先于全局模式。confirmed 表示该调用 id 是否已被用户确认。
func DecidePermission(tool *Tool, cfg Config, confirmed bool) (bool, string) {
	if tool.ReadOnly {
		return true, ""
	}
	if tool.AlwaysAsk {
		if confirmed {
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
		if confirmed {
			return true, ""
		}
		return false, "ask"
	default: // auto
		return true, ""
	}
}

// toolRoundFingerprint 计算一轮工具调用的指纹(工具名+参数哈希),用于循环检测。
func toolRoundFingerprint(calls []ToolCall) string {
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

// toolNamesOf 提取一轮调用的工具名列表(顺序敏感)。
func toolNamesOf(calls []ToolCall) []string {
	out := make([]string, 0, len(calls))
	for _, tc := range calls {
		out = append(out, tc.Function.Name)
	}
	return out
}

// sameToolNames 判断两轮工具名列表是否完全相同。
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

/* ---------------- 主循环 ---------------- */

// Run 执行一轮 agent 对话(工具调用循环),通过 host.Emit 推送过程事件。
// ws 为当前对话工作区(宿主解析后传入);结束时发 done 或 error。
func (e *Engine) Run(req StreamRequest, cfg Config, ws string, baseURL, apiKey, model string) {
	// 组装工具 schema:内置 + MCP(已连接),过滤禁用的工具
	disabled := map[string]bool{}
	for _, d := range cfg.DisabledTools {
		disabled[strings.TrimSpace(d)] = true
	}
	tools := e.host.ToolSchemas(disabled)

	// 会话取消(先建:工具执行上下文也挂在此 cancel 下,StopStream 可中断正在执行的工具)
	parent := e.baseCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	e.mu.Lock()
	e.streams[req.RequestId] = cancel
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.streams, req.RequestId)
		e.mu.Unlock()
	}()

	// 上下文
	system := BuildAgentSystem(cfg, ws, e.host)
	actx := context.WithValue(ctx, WorkspaceKey, ws)
	actx = context.WithValue(actx, HostKey, e.host)
	actx = context.WithValue(actx, ConvIdKey, req.ConvId)
	actx = context.WithValue(actx, ChangedFilesKey, &[]string{}) // 本次写操作变更的文件

	// 消息序列:早期对话已被压缩为摘要时直接复用(前端 compacted 回传)。
	messages := BuildAgentMessagesWithImages(req.History, req.CompactedSummary, req.CompactedCount, req.Prompt, req.VisionImages)

	// 上下文预算:前端解析模型上下文窗口后传入;0 = 兜底默认
	ctxLimit := req.MaxContextTokens
	if ctxLimit <= 0 {
		ctxLimit = DefaultContextTokens
	}

	var totalUsage Usage
	start := time.Now()
	var firstResp time.Time // 首个内容/工具增量时刻(首字延迟统计)

	// 累积所有轮次的正文输出(每轮独立 text 段;最终 done 发送全文拼接)
	var textParts []string
	var thinkParts []string
	lastThinkSeg := ""
	hasOpenThink := false
	lastTextSeg := ""
	hasOpenText := false
	markFirstResp := func() {
		if firstResp.IsZero() {
			firstResp = time.Now()
		}
	}

	// 循环检测:记录每轮的"工具调用指纹",相同指纹出现 loopRepeatTimes 次即弹窗。
	loopFreq := map[string]int{}
	loopAlerted := map[string]bool{}

	// 弱循环检测状态:连续多轮调用相同的工具名列表。
	var prevToolNames []string
	sameToolStreak := 0
	weakAlerted := false

	// 异常中断自动续跑计数(达到上限后不再续跑,避免无限循环/无限消耗)
	autoContinues := 0

	for round := 0; ; round++ {
		if ctx.Err() != nil {
			return // 用户停止
		}
		// 每轮工具调用前闭合正文段
		closeTextSeg := func() {
			if hasOpenText {
				e.host.Emit(StreamEvent{Kind: "text_end", ConvId: req.ConvId, RequestId: req.RequestId, SegId: lastTextSeg, Round: round})
				hasOpenText = false
			}
		}
		// 上下文预算检查:每轮调用前估算一次;超过阈值才触发摘要压缩(低频)
		if est := EstimateMessagesTokens(messages); est > int(float64(ctxLimit)*cfg.CompressThreshold/100) {
			if removed, covered, summary := e.host.Compact(ctx, req.ConvId, baseURL, apiKey, &messages, ctxLimit); removed > 0 {
				note := ",旧对话已摘要化"
				if summary == "" {
					note = "(摘要生成失败,旧消息已直接丢弃)"
				}
				e.host.Emit(StreamEvent{Kind: "context_compacted", ConvId: req.ConvId, RequestId: req.RequestId,
					Content:      fmt.Sprintf("上下文已压缩:丢弃 %d 条旧消息%s", removed, note),
					Summary:      summary,
					CoveredCount: covered})
			}
		}
		// 模型调用失败自动重试:网络波动/空闲超时等瞬时故障不直接中断任务,
		// 指数退避后重试同一轮;全部失败才上报错误退出。
		var resp *Resp
		var err error
		for attempt := 0; ; attempt++ {
			if attempt > 0 {
				if ctx.Err() != nil {
					return // 用户停止
				}
				// 收尾上次失败尝试残留的思考/正文段,重试内容以新段呈现
				if hasOpenThink {
					e.host.Emit(StreamEvent{Kind: "think_end", ConvId: req.ConvId, RequestId: req.RequestId, SegId: lastThinkSeg, Round: round})
					hasOpenThink = false
				}
				if hasOpenText {
					e.host.Emit(StreamEvent{Kind: "text_end", ConvId: req.ConvId, RequestId: req.RequestId, SegId: lastTextSeg, Round: round})
					hasOpenText = false
				}
				lastThinkSeg, lastTextSeg = "", ""
				e.host.Emit(StreamEvent{Kind: "model_retry", ConvId: req.ConvId, RequestId: req.RequestId,
					Content: fmt.Sprintf("模型调用失败(%v),正在重试(%d/%d)", err, attempt, modelRetryMax)})
				// 可取消退避:等待期间用户停止则立即返回
				timer := time.NewTimer(modelRetryBase << (attempt - 1))
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return
				}
			}
			resp, err = StreamLLM(ctx, e.host.HTTPClient(), baseURL, apiKey, model, system, messages, tools, req.Thinking, cfg.Temperature, round, attempt, StreamIdleTime,
				// 思考段:段 id 变化即新段(think_begin + 首个增量),其余为增量
				func(segId, delta string) {
					markFirstResp()
					if segId != lastThinkSeg {
						e.host.Emit(StreamEvent{Kind: "think_begin", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Round: round})
						lastThinkSeg = segId
						hasOpenThink = true
					}
					e.host.Emit(StreamEvent{Kind: "think_delta", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Delta: delta, Round: round})
				},
				// 思考段闭合:正文开始或本轮流结束
				func(segId string) {
					if hasOpenThink {
						e.host.Emit(StreamEvent{Kind: "think_end", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Round: round})
						hasOpenThink = false
					}
				},
				// 正文段:段 id 变化即新段(text_begin + 首个增量)
				func(segId, delta string) {
					markFirstResp()
					if segId != lastTextSeg {
						e.host.Emit(StreamEvent{Kind: "text_begin", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Round: round})
						lastTextSeg = segId
						hasOpenText = true
					}
					e.host.Emit(StreamEvent{Kind: "text_delta", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Delta: delta, Round: round})
				},
				// 工具名在流中一出现即显示到工具条(转圈表示执行中)
				func(index int, name string) {
					markFirstResp()
					e.host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
						CallId: fmt.Sprintf("stream-%d-%d", round, index), Tool: name, ToolLabel: e.host.ToolLabel(name), Round: round})
				},
			)
			if err == nil {
				break
			}
			if attempt >= modelRetryMax {
				break
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			e.host.Emit(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: "模型调用失败:" + err.Error()})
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

		// 每轮工具调用结束立即上报本轮用量
		e.host.Emit(StreamEvent{Kind: "usage", ConvId: req.ConvId, RequestId: req.RequestId, Usage: &resp.Usage})

		// 无工具调用 → 可能结束;先做异常中断检测(自动续跑)
		if len(resp.ToolCalls) == 0 {
			closeTextSeg()

			// 异常中断检测:流未正常收尾(没收到 [DONE] 或 finish_reason=length)
			// 属于硬性截断;否则当正文足够长时用一次轻量 AI 调用判断回复是否
			// 话没说完(如"现在读取代码定位根源:"之后戛然而止)。判定为异常
			// 时回填本轮正文并注入继续指令,进入下一轮续跑(有次数上限)。
			if ctx.Err() == nil && cfg.AutoContinue && autoContinues < autoContinueMax {
				abnormal := false
				reason := ""
				switch {
				case !resp.StreamDone:
					abnormal = true
					reason = "流式连接提前断开,回复未正常收尾"
				case resp.FinishReason == "length":
					abnormal = true
					reason = "回复因长度限制被截断"
				case len([]rune(resp.Content)) >= autoContinueMinText:
					if ok, why, jerr := JudgeAbnormalEnd(ctx, e.host.HTTPClient(), baseURL, apiKey, model, resp.Content); jerr == nil {
						abnormal, reason = ok, why
					} // 判断失败按正常结束处理(fail-open)
				}
				if abnormal && strings.TrimSpace(resp.Content) != "" {
					autoContinues++
					assistantMsg := map[string]any{"role": "assistant", "content": resp.Content}
					if resp.Reasoning != "" {
						assistantMsg["reasoning_content"] = resp.Reasoning
					}
					messages = append(messages, assistantMsg)
					messages = append(messages, map[string]any{
						"role": "user",
						"content": "系统提示:检测到你的上一条回复疑似被中断(" + reason + ")。" +
							"请从中断处继续完成任务,不要重复已输出的内容;若任务确已完成,请给出完整结论。",
					})
					e.host.Emit(StreamEvent{Kind: "auto_continue", ConvId: req.ConvId, RequestId: req.RequestId,
						Content: fmt.Sprintf("检测到回复疑似被中断(%s),已自动继续(%d/%d)", reason, autoContinues, autoContinueMax)})
					continue
				}
			}
			content := strings.Join(textParts, "\n\n---\n\n")
			if strings.TrimSpace(content) == "" {
				content = "(模型未返回内容)"
			}
			// 变更文件展示:本次写工具修改过的文件以 show_files 附件形式排在回复末尾
			if atts := AttachChangedFiles(actx); len(atts) > 0 {
				callId := "stream-changed-files"
				e.host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: "show_files", Round: round})
				e.host.Emit(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: "show_files",
					Result:      fmt.Sprintf("已修改 %d 个文件:%s", len(atts), strings.Join(AttsNames(atts), "、")),
					Attachments: atts})
			}
			firstMs := int64(0)
			if !firstResp.IsZero() {
				firstMs = firstResp.Sub(start).Milliseconds()
			}
			e.host.Emit(StreamEvent{
				Kind: "done", ConvId: req.ConvId, RequestId: req.RequestId,
				Content: content, ThinkContent: strings.Join(thinkParts, ""), Usage: &totalUsage,
				FirstMs: firstMs,
				TotalMs: time.Since(start).Milliseconds(),
			})
			return
		}
		// 本轮有工具调用:正文段先闭合
		closeTextSeg()

		// 组装 assistant 消息(带 tool_calls);thinking 模型要求完整回传 reasoning_content
		assistantMsg := map[string]any{"role": "assistant", "content": resp.Content}
		if resp.Reasoning != "" {
			assistantMsg["reasoning_content"] = resp.Reasoning
		}
		tcs := make([]ToolCall, 0, len(resp.ToolCalls))
		for _, tc := range resp.ToolCalls {
			tcs = append(tcs, tc)
		}
		assistantMsg["tool_calls"] = tcs
		messages = append(messages, assistantMsg)

		// 逐个执行工具(事件 CallId 用 stream-<round>-<idx>;发给模型的 tool_call_id 用真实 tc.ID)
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
			tool, found := e.host.FindTool(toolName)
			if !found {
				// 未知工具:反馈给模型
				e.host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Args: tc.Function.Arguments, Round: round})
				e.host.Emit(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Error: "未知工具"})
				messages = append(messages, map[string]any{
					"role": "tool", "tool_call_id": tc.ID, "content": "错误:未知工具 " + toolName,
				})
				continue
			}
			// 禁用工具检查
			if disabled[toolName] {
				e.host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Args: tc.Function.Arguments, Round: round})
				e.host.Emit(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Error: "工具已被禁用"})
				messages = append(messages, map[string]any{
					"role": "tool", "tool_call_id": tc.ID, "content": "错误:工具 " + toolName + " 已被禁用,请勿调用",
				})
				continue
			}
			allowed, why := DecidePermission(tool, cfg, e.host.ToolAskConfirmed(callId))
			if !allowed && (why == "ask" || why == "always") {
				// run_command 命令级风险:yolo 模式下仅高危命令仍需确认,低危直接放行
				if e.host.CommandYoloSkip(cfg, tool, argsRaw, Workspace(actx)) {
					allowed = true
				} else {
					e.host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
						CallId: callId, Tool: toolName, ToolLabel: e.host.ToolLabel(toolName), Args: tc.Function.Arguments, Round: round})
					allowed = e.host.AskTool(ctx, StreamEvent{
						Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId, CallId: callId,
					}, toolName, tc.Function.Arguments)
				}
			}
			if !allowed {
				e.host.Emit(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Error: "用户拒绝"})
				messages = append(messages, map[string]any{
					"role": "tool", "tool_call_id": tc.ID, "content": "错误:用户拒绝了该工具调用",
				})
				continue
			}

			// 执行(tool_begin 幂等:流中已上报工具名,这里补全参数)
			e.host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
				CallId: callId, Tool: toolName, ToolLabel: e.host.ToolLabel(toolName), Args: tc.Function.Arguments, Round: round})
			// 执行。run_command 自带超时(最长 30 分钟),agent 层不额外套 300s 硬超时。
			toolCtx := actx
			tCancel := func() {}
			if toolName != "run_command" {
				toolCtx, tCancel = context.WithTimeout(actx, agentToolTime)
			}
			// 注入工具调用上下文(ask_user 发表单/阻塞需要 callId、requestId)
			toolCtx = context.WithValue(toolCtx, CallIdKey, callId)
			toolCtx = context.WithValue(toolCtx, RequestIdKey, req.RequestId)
			result, err := e.host.ExecuteTool(toolCtx, toolName, argsRaw)
			tCancel()

			ev := StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
				CallId: callId, Tool: toolName, ToolLabel: e.host.ToolLabel(toolName), Result: result, Round: round}
			if err != nil {
				ev.Error = err.Error()
				ev.Result = "错误: " + err.Error()
			}
			e.host.Emit(ev)
			// 回填给模型的工具结果:价值分级 + 落盘 + 预览
			feedText := result
			if ev.Error != "" {
				feedText = ev.Result
			}
			feedContent, _ := e.host.FeedResult(req.ConvId, toolName, argsRaw, feedText, err)
			messages = append(messages, map[string]any{
				"role": "tool", "tool_call_id": tc.ID, "content": feedContent,
			})
		}

		// 循环检测:本轮工具调用指纹重复出现即弹窗让用户决定
		if fp := toolRoundFingerprint(resp.ToolCalls); fp != "" {
			loopFreq[fp]++
			if loopFreq[fp] >= loopRepeatTimes && !loopAlerted[fp] {
				loopAlerted[fp] = true
				if !e.host.AskLoop(ctx, req, fp) {
					e.host.Emit(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId,
						Error: "检测到工具调用循环,已停止"})
					return
				}
				loopFreq[fp] = 0
			}
		}

		// 弱循环检测:连续多轮调用相同的工具名列表
		curNames := toolNamesOf(resp.ToolCalls)
		if sameToolNames(prevToolNames, curNames) {
			sameToolStreak++
		} else {
			sameToolStreak = 0
		}
		if sameToolStreak >= weakLoopRepeatTimes && !weakAlerted {
			weakAlerted = true
			if !e.host.AskLoop(ctx, req, fmt.Sprintf("连续 %d 轮调用相同的工具,疑似循环", weakLoopRepeatTimes)) {
				e.host.Emit(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId,
					Error: "检测到工具调用循环,已停止"})
				return
			}
			sameToolStreak = 0
		}
		prevToolNames = curNames
	}
}
