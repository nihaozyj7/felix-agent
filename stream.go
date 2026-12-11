package main

import (
	"encoding/json"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"felix/agent"
)

/* ================= 流式对话(SSE → EventsEmit,支持思考过程与取消) ================= */

// StreamRequest / Usage / StreamEvent 定义迁移至 felix/agent 包,此处保留别名便于现有代码兼容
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

/* 思考模式参数字典:定义迁移至 felix/agent 包,此处保留别名,便于现有代码与测试兼容。 */
const (
	thinkingOff    = agent.ThinkingOff
	thinkingLow    = agent.ThinkingLow
	thinkingMedium = agent.ThinkingMedium
	thinkingHigh   = agent.ThinkingHigh
)

// thinkingParamFor 委托 agent.ThinkingParamFor(定义已迁移至 felix/agent 包)。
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

	// 上一轮的任务清单若已全部勾选完成,新消息等于开新活:先清掉 plan.md,
	// 否则技能会在第 0 步读到「全部 [x]」而跳过拆分(见 cleanupFinishedPlan)。
	a.cleanupFinishedPlan(req.ConvId)

	// 协同 agent 在主对话没在跑时发来的消息:前置到本轮输入(见 collab_run.go)。
	// 主对话正在跑的时候它们走引导注入,不会堆到这里。
	if pre := a.takeCollabInbox(req.ConvId); pre != "" {
		req.Prompt = pre + "\n\n" + req.Prompt
	}
	// 协同 agent 读「主对话最近 N 条消息」靠这份快照(见 collab.go 的 transcript)
	a.CollabManager().snapshotMainHistory(req.ConvId, req.Prompt, req.History)

	a.emitStream(StreamEvent{Kind: "start", ConvId: req.ConvId, RequestId: req.RequestId, Model: model})

	/* 对话自身即 agent:总是启用工具调用循环(内置 + MCP 工具) */
	a.runAgent(req, cfg, baseURL, apiKey, model)
}

// StopStream 取消指定请求的流式生成(前端停止按钮调用)
func (a *App) StopStream(requestId string) {
	a.engine.Stop(requestId)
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

	prompt := promptText("meta", map[string]any{"Text": text})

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
