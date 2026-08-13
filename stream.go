package main

import (
	"encoding/json"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"bee/agent"
)

/* ================= 流式对话(SSE → EventsEmit,支持思考过程与取消) ================= */

// StreamRequest / Usage / StreamEvent 定义迁移至 bee/agent 包,此处保留别名便于现有代码兼容
type StreamRequest = agent.StreamRequest
type Usage = agent.Usage
type StreamEvent = agent.StreamEvent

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

/* 思考模式参数字典:定义迁移至 bee/agent 包,此处保留别名,便于现有代码与测试兼容。 */
const (
	thinkingOff    = agent.ThinkingOff
	thinkingLow    = agent.ThinkingLow
	thinkingMedium = agent.ThinkingMedium
	thinkingHigh   = agent.ThinkingHigh
)

// thinkingParamFor 委托 agent.ThinkingParamFor(定义已迁移至 bee/agent 包)。
func thinkingParamFor(model, level string) map[string]any {
	return agent.ThinkingParamFor(model, level)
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
