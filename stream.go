package main

import (
	"encoding/json"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

/* ================= 流式对话(SSE → EventsEmit,支持思考过程与取消) ================= */

type StreamRequest struct {
	Prompt    string    `json:"prompt"`
	History   []ChatMsg `json:"history"`
	Model     string    `json:"model"`
	ConvId    string    `json:"convId"`
	RequestId string    `json:"requestId"`
	Thinking  bool      `json:"thinking"` // 思考模式开关(注入 thinking 参数,见 thinkingParamFor;纯推理模型自动忽略)
	// 模型上下文窗口上限(前端按模型表解析 auto 后传入;0 = Go 端兜底默认)
	// 用于上下文预算检查与摘要压缩触发
	MaxContextTokens int `json:"maxContextTokens"`
	// 早期对话已被压缩为摘要的部分(前端 compacted 回传):
	// CompactedSummary 为摘要文本,CompactedCount 为其覆盖的前端历史条数。
	// Go 端直接用摘要替换该段历史,避免每轮重复压缩同样的旧内容(A1)。
	CompactedSummary string `json:"compactedSummary"`
	CompactedCount   int    `json:"compactedCount"`
}

type Usage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	CacheHitTokens   int `json:"cacheHitTokens"`
	CacheMissTokens  int `json:"cacheMissTokens"`
	// 思考过程 token(部分 API 提供 reasoning_tokens 或
	// completion_tokens_details.reasoning_tokens;拿不到时为 0)
	ReasoningTokens int `json:"reasoningTokens"`
}

type StreamEvent struct {
	Kind string `json:"kind"` // "start" | "think_begin" | "think_delta" | "think_end" | "text_begin" | "text_delta" | "text_end" | "tool_begin" | "tool_result" | "tool_ask" | "usage" | "loop_detected" | "context_compacted" | "done" | "error"
	Seq  uint64 `json:"seq"`  // 事件全局序号(emitStream 统一分配,单调递增)
	// 段事件字段:think/text 段用 SegId 标识,增量统一走 Delta(think_delta / text_delta)
	SegId        string `json:"segId,omitempty"`
	ConvId       string `json:"convId"`
	RequestId    string `json:"requestId"`
	Model        string `json:"model"`
	Delta        string `json:"delta,omitempty"`        // 段增量(think_delta / text_delta)
	Content      string `json:"content,omitempty"`      // done:全部轮次正文拼接(段间 --- 分隔)
	ThinkContent string `json:"thinkContent,omitempty"` // done:全部轮次思考拼接
	Error        string `json:"error,omitempty"`
	Usage        *Usage `json:"usage,omitempty"`
	FirstMs      int64  `json:"firstMs,omitempty"`
	TotalMs      int64  `json:"totalMs,omitempty"`
	/* ---- agent 工具调用事件字段 ---- */
	CallId      string       `json:"callId,omitempty"`      // 工具调用 id
	Tool        string       `json:"tool,omitempty"`        // 工具名
	ToolLabel   string       `json:"toolLabel,omitempty"`   // MCP 工具可读原名(server / tool),供前端显示
	Args        string       `json:"args,omitempty"`        // 工具参数(JSON 字符串)
	Result      string       `json:"result,omitempty"`      // 工具执行结果
	Round       int          `json:"round,omitempty"`       // 工具循环轮次
	Attachments []Attachment `json:"attachments,omitempty"` // 工具结果附件(如 show_files / 变更文件展示)
	/* ---- context_compacted 事件字段(A1:摘要复用) ---- */
	Summary      string `json:"summary,omitempty"`      // 生成的摘要(空 = 未生成,如免费裁剪或降级丢弃)
	CoveredCount int    `json:"coveredCount,omitempty"` // 被覆盖的前端历史条数(user + 纯文本 assistant)
}

const streamEventTopic = "chat:stream"

func (a *App) emitStream(ev StreamEvent) {
	// 统一分配全局序号:任何 emit(含测试 emitHook 路径)都保证单调递增,
	// 前端据此对事件日志排序/重放,乱序到达也能重建正确顺序
	a.seqMu.Lock()
	a.streamSeq++
	ev.Seq = a.streamSeq
	a.seqMu.Unlock()
	if a.emitHook != nil {
		a.emitHook(ev)
		return
	}
	runtime.EventsEmit(a.ctx, streamEventTopic, ev)
}

/* 思考模式参数字典:按模型名关键词匹配主流供应商的请求体参数。
 * 开关由用户设置控制(开启=思考,关闭=不思考);纯推理模型
 * (模型名含 reasoner/thinking)不支持参数关闭,返回 nil 不注入。 */
var thinkingParamRules = []struct {
	Keys  []string
	Param string
	Value func(on bool) any
}{
	// OpenAI o1/o3/o4/gpt-5 等:reasoning_effort(none 关闭思考)
	{Keys: []string{"o1", "o3", "o4", "gpt-5"}, Param: "reasoning_effort", Value: func(on bool) any {
		if on {
			return "medium"
		}
		return "none"
	}},
	// DeepSeek 等:thinking.type(enabled/disabled)
	{Keys: []string{"deepseek"}, Param: "thinking", Value: func(on bool) any {
		if on {
			return map[string]any{"type": "enabled"}
		}
		return map[string]any{"type": "disabled"}
	}},
	// 通义千问 qwen 混合思考模型:enable_thinking
	{Keys: []string{"qwen"}, Param: "enable_thinking", Value: func(on bool) any { return on }},
	// Kimi / Moonshot:thinking
	{Keys: []string{"kimi", "moonshot"}, Param: "thinking", Value: func(on bool) any { return on }},
	// GLM / 智谱:thinking.type
	{Keys: []string{"glm", "chatglm", "zhipu", "bigmodel"}, Param: "thinking", Value: func(on bool) any {
		if on {
			return map[string]any{"type": "enabled"}
		}
		return map[string]any{"type": "disabled"}
	}},
}

// thinkingParamFor 按模型名匹配思考开关参数;纯推理模型(reasoner 等)无法关闭思考,返回 nil 不注入
func thinkingParamFor(model string, on bool) map[string]any {
	m := strings.ToLower(model)
	if strings.Contains(m, "reasoner") || strings.Contains(m, "thinking") {
		return nil
	}
	for _, rule := range thinkingParamRules {
		for _, k := range rule.Keys {
			if strings.Contains(m, k) {
				return map[string]any{rule.Param: rule.Value(on)}
			}
		}
	}
	return nil
}

// StartStream 发起流式对话:SSE 增量(正文 + 思考内容)通过 "chat:stream" 事件推送。
// 可被 StopStream 取消;取消时前端已处理消息状态,Go 端不再补发 error。
func (a *App) StartStream(req StreamRequest) {
	cfg := a.loadSettings()
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		a.emitStream(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: "未配置 API 密钥,请先在设置中填写"})
		return
	}

	baseURL := strings.TrimRight(cfg.APIServer, "/")
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}
	model := resolveModel(req.Model, cfg)
	if model == "" {
		a.emitStream(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: "未配置模型,请先在设置中添加"})
		return
	}

	a.emitStream(StreamEvent{Kind: "start", ConvId: req.ConvId, RequestId: req.RequestId, Model: model})

	/* 对话自身即 agent:总是启用工具调用循环(内置 + MCP 工具) */
	a.runAgent(req, cfg, baseURL, apiKey, model)
	return
}

// StopStream 取消指定请求的流式生成(前端停止按钮调用)
func (a *App) StopStream(requestId string) {
	a.mu.Lock()
	cancel, ok := a.streams[requestId]
	a.mu.Unlock()
	if ok {
		cancel()
	}
}

/* ================= 标题 / 摘要生成(用低成本标题模型) ================= */

type MetaResult struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Error   string `json:"error"`
}

// GenerateMeta 使用设置中的标题生成模型,为第一条用户消息生成对话标题与摘要。
func (a *App) GenerateMeta(text string) MetaResult {
	cfg := a.loadSettings()
	model := strings.TrimSpace(cfg.TitleModel)
	if model == "" {
		return MetaResult{Error: "未配置标题生成模型"}
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return MetaResult{Error: "未配置 API 密钥"}
	}
	baseURL := strings.TrimRight(cfg.APIServer, "/")
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}

	prompt := "你是对话标题助手。根据用户的第一条消息,生成对话标题与一句话摘要。" +
		"标题不超过 15 个字,摘要不超过 25 个字。只输出 JSON,不要任何其他文字:{\"title\":\"...\",\"summary\":\"...\"}\n\n用户消息:\n" + text

	reply, err := callLLM(baseURL, apiKey, model, prompt, nil)
	if err != nil || strings.TrimSpace(reply) == "" {
		return MetaResult{Error: "标题生成失败"}
	}

	jsonStr := extractJSON(reply)
	var parsed struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
	}
	if jsonStr != "" && json.Unmarshal([]byte(jsonStr), &parsed) == nil {
		return MetaResult{
			Title:   strings.TrimSpace(parsed.Title),
			Summary: strings.TrimSpace(parsed.Summary),
		}
	}
	return MetaResult{Error: "标题生成解析失败"}
}

func extractJSON(s string) string {
	if i := strings.Index(s, "{"); i >= 0 {
		if j := strings.LastIndex(s, "}"); j > i {
			return s[i : j+1]
		}
	}
	return ""
}
