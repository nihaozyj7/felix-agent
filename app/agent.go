package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"runtime/debug"
	"time"

	"felix/agent"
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

// agentCtxKey 工具执行上下文的键类型(定义迁移至 felix/agent 包,此处保留别名便于兼容)
type agentCtxKey = agent.CtxKey

// agentStreamIdleTime 流式响应空闲超时:从最后一次收到数据开始计时,超过该时长
// 无任何数据到达视为连接卡死,主动断开。正常思考/输出 token 会持续到达
// (如 DeepSeek reasoner 思考逐 token 流出),不会触发;该超时替代原 http.Client
// 总时长超时(总时长从请求发出起算,思考较久会误断流)。包级变量便于测试覆盖。
var agentStreamIdleTime = 180 * time.Second

// userAnswerTimeout 等待用户回答(工具授权确认 / ask_user 表单 / 循环检测确认)的超时。
// 用户可能离开一段时间后再回来操作,过短会导致提交时已被判定为拒绝/失败;
// 设为 1 小时,给足用户阅读与填写的时间。
const userAnswerTimeout = 1 * time.Hour

/* ---------------- 权限 ---------------- */

// permissionDecide 权限决策(委托 agent.DecidePermission,保留宿主侧方法便于测试与兼容)。
func (a *App) permissionDecide(tool *Tool, cfg Settings, callId string) (bool, string) {
	return agent.DecidePermission(tool, cfg.agentConfig(), a.toolAskConfirmed(callId))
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
	// ACP 无窗口模式:改问协议客户端(见 acp_bridge.go)
	if a.acpHooks != nil {
		return a.acpHooks.askTool(ctx, ev, toolName, args)
	}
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
	case <-time.After(userAnswerTimeout):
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
// 前端回传的是结构化 JSON(见 formanswers.go),这里渲染成可读文本交给模型。
// 用户「取消」与「超时」都不算工具失败(模型应据此换问法或继续),
// 只有整轮被停止(ctx 取消)才返回错误。
func (a *App) requestForm(ctx context.Context, convId, requestId, callId, formJSON string) (string, error) {
	// ACP 无窗口模式:没有表单 UI,直接告知模型换种问法(见 acp_bridge.go)
	if a.acpHooks != nil {
		return a.acpHooks.askForm(ctx, convId, requestId, callId, formJSON)
	}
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
	start := time.Now()
	select {
	case answers := <-ch:
		// 带上等待时长:模型据此判断「用户是随手选的还是在认真填」,
		// 也避免它以为工具瞬间返回而紧接着追加同类提问。
		return formAnswersForModel(answers) + fmt.Sprintf("\n\n(用户填写耗时 %.0f 秒)", time.Since(start).Seconds()), nil
	case <-ctx.Done():
		return "", fmt.Errorf("用户取消了表单填写(等待 %.0f 秒后取消)", time.Since(start).Seconds())
	case <-time.After(userAnswerTimeout):
		return fmt.Sprintf("用户未在限定时间内填写表单(已等待 %.0f 秒,超时跳过)。如需这些信息,请用更少、更具体的问题再问一次。", time.Since(start).Seconds()), nil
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

/* ---------------- 非流式带工具调用 ---------------- */

// llmToolCall 模型工具调用(定义迁移至 felix/agent 包,此处保留别名便于现有代码兼容)
type llmToolCall = agent.ToolCall

// llmResp 流式调用结果(定义迁移至 felix/agent 包,此处保留别名便于现有代码兼容)
type llmResp = agent.Resp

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
	result, err = tool.Handler(ctx, args)
	if err == nil {
		/* 登记对工作区的改动,供对话结束时版本提交挑候选(见 workspace_dirty.go);
		 * 失败的工具不改动文件,不登记 */
		a.noteToolWorkspaceChange(ctx, name, args)
	}
	return result, err
}

// requestLoopAsk 检测到疑似循环时弹窗询问用户是否继续;返回 true=继续, false=结束
func (a *App) requestLoopAsk(ctx context.Context, req StreamRequest, detail string) bool {
	// ACP 无窗口模式:没人能点「继续」,结束本轮(见 acp_bridge.go)
	if a.acpHooks != nil {
		return a.acpHooks.askLoop(ctx, req, detail)
	}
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
	case <-time.After(userAnswerTimeout):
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

// streamLLMWithTools 流式调用(委托 agent.StreamLLM;保留宿主侧包装,便于现有代码与测试兼容)。
func (a *App) streamLLMWithTools(ctx context.Context, baseURL, apiKey, model, system string,
	messages []map[string]any, tools []map[string]any, thinking string, round int,
	onThinkDelta func(segId, delta string), onThinkEnd func(segId string),
	onTextDelta func(segId, delta string), onToolStart func(index int, name string)) (*llmResp, error) {
	return agent.StreamLLM(ctx, a.llmHTTPClient(), baseURL, apiKey, model, system,
		messages, tools, thinking, 0, round, 0, agentStreamIdleTime,
		onThinkDelta, onThinkEnd, onTextDelta, onToolStart, nil)
}
