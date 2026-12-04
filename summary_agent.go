package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"felix/agent"
	"felix/ctxlog"
)

/* ---------------- 轮末摘要子 agent ----------------
 *
 * 摘要不由代码拼:代码只能做机械累加(把每轮的记录一行行接上去),那不是摘要,
 * 只是越来越长的流水账。摘要必须是一次「重写」,而重写需要判断力 ——
 * 哪些资料下一轮还能复用、用户已经拍板了什么、哪些是废话。
 *
 * 所以轮末压缩开一个只读的子 agent 来做这件事:
 *   - 给它「已有摘要 + 本轮记录」,以及 ls/read/grep/glob 四个只读工具;
 *   - 它可以自己去核对工作区(路径是否存在、文件里到底是什么),而不是转述转述再转述;
 *   - 产出「可复用资料 / 用户的决策树 / 近期重要信息」三类内容的当前状态快照。
 *
 * 约束:
 *   - 工具白名单是硬编码的只读工具,且不走 executeTool(那条路会弹确认条):
 *     后台摘要绝不能出现要用户点一下才能继续的交互。
 *   - 轮数有上限,最后一轮禁用工具强制它给答案;上限内仍拿不到正文 = 本次失败,
 *     调用方据此不写回(历史原文照旧进下一轮)。
 */

const (
	// summaryAgentMaxRounds 子 agent 的工具循环上限(一次工具调用算一轮)。
	// 够它核对几处路径与文件;再多说明它在漫游,不如让它直接给答案。
	summaryAgentMaxRounds = 8
	// summaryAgentToolResultChars 单条工具结果回填上限:摘要要事实不要全文,
	// 整文件读回只会把上下文撑爆,还得不出更准的结论。
	summaryAgentToolResultChars = 6000
)

// summaryAgentTools 摘要子 agent 可用的只读工具(白名单,同时也是给模型看的清单)。
var summaryAgentTools = []string{"ls", "read", "grep", "glob"}

// summaryToolSchemas 组装摘要子 agent 的工具 schema:白名单 + 只读双重过滤。
// 复核一次只读是防未来有人在白名单里加进写工具。
func summaryToolSchemas(model string) []map[string]any {
	out := make([]map[string]any, 0, len(summaryAgentTools))
	for _, s := range builtinToolSchemasFor(agent.ToolView{Model: model}) {
		fn, _ := s["function"].(map[string]any)
		if fn == nil {
			continue
		}
		name, _ := fn["name"].(string)
		if !slices.Contains(summaryAgentTools, name) {
			continue
		}
		if t := findBuiltinTool(name); t == nil || !t.ReadOnly {
			continue
		}
		out = append(out, s)
	}
	return out
}

// runSummaryAgent 跑一次摘要子 agent,返回摘要正文与工具调用轮数。
// prev 为已有摘要(可为空),round 为本轮记录(前端整理的需求 + 工具清单 + 结论)。
func (a *App) runSummaryAgent(ctx context.Context, convId, ws, baseURL, apiKey, model, prev, round string) (string, int, error) {
	// 标记「后台子 agent」:工具据此跳过依赖主对话上文的优化(见 agent.SummaryAgentKey)
	ctx = context.WithValue(ctx, agent.SummaryAgentKey, true)
	tools := summaryToolSchemas(model)
	system := promptText("round_summary", map[string]any{
		"Workspace": ws,
		"Tools":     strings.Join(summaryAgentTools, " / "),
		"Max":       roundCompactSummaryChars,
	})
	var user strings.Builder
	user.WriteString("【已有摘要】\n")
	if strings.TrimSpace(prev) == "" {
		user.WriteString("(空)\n")
	} else {
		user.WriteString(prev)
		user.WriteString("\n")
	}
	user.WriteString("\n【本轮记录】\n")
	user.WriteString(round)

	messages := []map[string]any{
		{"role": "system", "content": system},
		{"role": "user", "content": user.String()},
	}

	toolRounds := 0
	/* 摘要模型不支持工具调用时(本机 gateway、部分推理模型的 400),一直带着 tools 会每次
	 * 都失败 —— 用户看到的现象是「开关开着,摘要却从没更新过」。首次请求失败就降级成
	 * 一次无工具调用:拿不到工作区核对能力,至少还能凭「已有摘要 + 本轮记录」重写摘要。 */
	toolsDropped := false
	for i := 0; i < summaryAgentMaxRounds; i++ {
		// 最后一轮禁用工具:轮数用尽时必须让它把结论写出来,而不是继续查下去。
		last := i == summaryAgentMaxRounds-1
		send := tools
		if toolsDropped {
			send = nil
		}
		content, calls, err := callLLMWithTools(ctx, sharedLLMClient120(), baseURL, apiKey, model,
			messages, send, roundCompactMaxTokens, last)
		if err != nil && i == 0 && len(tools) > 0 && !toolsDropped {
			ctxlog.Emit(convId, "round_compact", map[string]any{
				"mode": "agent", "ok": true, "model": model,
				"warn": "摘要模型不支持工具调用,已降级为无工具单次调用: " + err.Error(),
			})
			toolsDropped = true
			content, calls, err = callLLMWithTools(ctx, sharedLLMClient120(), baseURL, apiKey, model,
				messages, nil, roundCompactMaxTokens, true)
		}
		if err != nil {
			return "", toolRounds, err
		}
		if len(calls) == 0 || last {
			text := strings.TrimSpace(content)
			if text == "" {
				return "", toolRounds, fmt.Errorf("上游未返回摘要正文")
			}
			return text, toolRounds, nil
		}
		messages = append(messages, assistantToolCallMsg(content, calls))
		for j, c := range calls {
			if strings.TrimSpace(c.ID) == "" {
				c.ID = fmt.Sprintf("call_%d_%d", i, j)
			}
			out := a.runSummaryTool(ctx, convId, ws, model, c.Function.Name, c.Function.Arguments)
			messages = append(messages, map[string]any{
				"role": "tool", "tool_call_id": c.ID, "content": out,
			})
		}
		toolRounds += len(calls)
	}
	return "", toolRounds, fmt.Errorf("工具循环超出 %d 轮仍未给出摘要", summaryAgentMaxRounds)
}

// runSummaryTool 执行摘要子 agent 的一次工具调用。
// 只允许白名单内的只读工具,且直接调 Handler(不经 executeTool:那条路会弹确认条,
// 后台任务弹窗会让整轮摘要卡死)。
func (a *App) runSummaryTool(ctx context.Context, convId, ws, model, name, args string) string {
	if !slices.Contains(summaryAgentTools, name) {
		return fmt.Sprintf("不可用:摘要子 agent 只能使用 %s,无法调用 %s",
			strings.Join(summaryAgentTools, " / "), name)
	}
	t, ok := a.FindTool(name)
	if !ok || t.Handler == nil || !t.ReadOnly {
		return fmt.Sprintf("不可用:工具 %s 不存在或不是只读工具", name)
	}
	tctx := context.WithValue(ctx, agent.WorkspaceKey, ws)
	tctx = context.WithValue(tctx, agent.HostKey, a)
	tctx = context.WithValue(tctx, agent.ConvIdKey, convId)
	tctx = context.WithValue(tctx, agent.ModelKey, model)
	out, err := t.Handler(tctx, json.RawMessage(args))
	if err != nil {
		return "错误:" + err.Error()
	}
	return truncate(out, summaryAgentToolResultChars)
}

// assistantToolCallMsg 组装给上游的 assistant 工具调用消息(OpenAI 格式)。
func assistantToolCallMsg(content string, calls []agent.ToolCall) map[string]any {
	tcs := make([]map[string]any, 0, len(calls))
	for _, c := range calls {
		tcs = append(tcs, map[string]any{
			"id":   c.ID,
			"type": "function",
			"function": map[string]any{
				"name":      c.Function.Name,
				"arguments": c.Function.Arguments,
			},
		})
	}
	return map[string]any{"role": "assistant", "content": content, "tool_calls": tcs}
}

// callLLMWithTools 非流式 LLM 调用,支持工具调用往返(摘要子 agent 专用)。
// disableTools=true 时下发 tool_choice=none:轮数用尽后强制模型出正文。
func callLLMWithTools(ctx context.Context, client *http.Client, baseURL, apiKey, model string,
	messages []map[string]any, tools []map[string]any, maxTokens int, disableTools bool) (string, []agent.ToolCall, error) {
	body := map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   false,
	}
	if maxTokens > 0 {
		body["max_tokens"] = maxTokens
	}
	if len(tools) > 0 {
		body["tools"] = tools
		if disableTools {
			body["tool_choice"] = "none"
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("llm http %d: %s", resp.StatusCode, truncate(string(data), 300))
	}
	// arguments 在标准实现里是字符串,但部分服务端回对象,统一按 RawMessage 收再转字符串
	var parsed struct {
		Choices []struct {
			// finish_reason:截断("length")时正文是半截的,不能当成一份完整摘要
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string          `json:"name"`
						Arguments json.RawMessage `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return "", nil, err
	}
	if len(parsed.Choices) == 0 {
		return "", nil, fmt.Errorf("llm 返回空 choices")
	}
	/* 被 max_tokens 截断时正文是半截的,而截断通常砍在末尾 —— 正好是「近期重要信息 /
	 * 待办断点」。把它当成完整摘要写回,后面所有轮次都带着一份残缺摘要。宁可本轮不压缩。 */
	if parsed.Choices[0].FinishReason == "length" {
		return "", nil, fmt.Errorf("摘要输出被 max_tokens 截断(finish_reason=length),不作为完整摘要写回")
	}
	msg := parsed.Choices[0].Message
	calls := make([]agent.ToolCall, 0, len(msg.ToolCalls))
	for _, tc := range msg.ToolCalls {
		args := strings.TrimSpace(string(tc.Function.Arguments))
		if args == "" {
			args = "{}"
		}
		// 对象形态的 arguments 原样透传即为合法 JSON;字符串形态需要解包一层
		if strings.HasPrefix(args, `"`) {
			var s string
			if err := json.Unmarshal(tc.Function.Arguments, &s); err == nil {
				args = s
			}
		}
		call := agent.ToolCall{ID: tc.ID, Type: tc.Type}
		call.Function.Name = tc.Function.Name
		call.Function.Arguments = args
		calls = append(calls, call)
	}
	return msg.Content, calls, nil
}
