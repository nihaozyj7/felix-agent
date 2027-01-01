package main

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"felix/agent"
)

/* ================= 流式对话(SSE → EventsEmit,支持思考过程与取消) ================= */

// StreamRequest / Usage / StreamEvent 定义迁移至 felix/agent 包,此处保留别名便于现有代码兼容
type StreamRequest = agent.StreamRequest
type Usage = agent.Usage
type StreamEvent = agent.StreamEvent

const (
	streamEventTopic       = "chat:stream"
	streamDeltaBatchWindow = 16 * time.Millisecond
)

type streamDeltaBatch struct {
	items []StreamEvent
	timer *time.Timer
}

/* 文本/思考增量合批:上游每个 SSE chunk 都回调一次,快模型每秒几十上百个 delta,
 * 每个都经 Wails EventsEmit(JSON 序列化 + IPC),而前端播放器本来就按 rAF 批量重绘。
 * 这里在真实运行时(emitHook == nil)把同一 segment 的 text_delta/think_delta 在
 * 16ms 窗口内合并成一条;遇到任何非 delta 事件(think_end/text_end/done/error/tool_*)
 * 先把待发增量按顺序冲出去,保证与其它事件的前后顺序不变。
 * 测试走 emitHook 注入,保持逐条即时派发不变。 */
var (
	streamBatchMu sync.Mutex // 同时串行化缓冲与发射顺序(定时器与主循环并发)
	streamBatches = map[string]*streamDeltaBatch{}
)

func (a *App) bufferStreamDelta(ev StreamEvent) {
	streamBatchMu.Lock()
	b := streamBatches[ev.RequestId]
	if b == nil {
		b = &streamDeltaBatch{}
		streamBatches[ev.RequestId] = b
	}
	if n := len(b.items); n > 0 && b.items[n-1].Kind == ev.Kind && b.items[n-1].SegId == ev.SegId &&
		b.items[n-1].ConvId == ev.ConvId && b.items[n-1].Round == ev.Round && b.items[n-1].Model == ev.Model {
		b.items[n-1].Delta += ev.Delta
	} else {
		b.items = append(b.items, ev)
	}
	if b.timer == nil {
		reqId := ev.RequestId
		b.timer = time.AfterFunc(streamDeltaBatchWindow, func() { a.flushStreamDeltas(reqId) })
	}
	streamBatchMu.Unlock()
}

// flushStreamDeltas 把某请求待发的合并增量立即按顺序发出(调用方负责 streamBatchMu 之外/之内均可)。
func (a *App) flushStreamDeltas(reqId string) {
	streamBatchMu.Lock()
	b := streamBatches[reqId]
	if b == nil {
		streamBatchMu.Unlock()
		return
	}
	delete(streamBatches, reqId)
	if b.timer != nil {
		b.timer.Stop()
	}
	for i := range b.items {
		a.emitStreamNow(b.items[i])
	}
	streamBatchMu.Unlock()
}

func (a *App) emitStream(ev StreamEvent) {
	if a.emitHook != nil {
		a.emitStreamNow(ev)
		return
	}
	if (ev.Kind == "text_delta" || ev.Kind == "think_delta") && ev.RequestId != "" && ev.Delta != "" {
		a.bufferStreamDelta(ev)
		return
	}
	// 非增量事件:先冲出同一请求的待发增量,再发本事件,顺序与不合并时一致
	streamBatchMu.Lock()
	if b := streamBatches[ev.RequestId]; b != nil {
		delete(streamBatches, ev.RequestId)
		if b.timer != nil {
			b.timer.Stop()
		}
		for i := range b.items {
			a.emitStreamNow(b.items[i])
		}
	}
	a.emitStreamNow(ev)
	streamBatchMu.Unlock()
}

// emitStreamNow 立即派发单个事件(分配全局递增 seq)。
func (a *App) emitStreamNow(ev StreamEvent) {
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
	thinkingXHigh  = agent.ThinkingXHigh
	thinkingMax    = agent.ThinkingMax
)

// thinkingParamFor 委托 agent.ThinkingParamFor(定义已迁移至 felix/agent 包)。
func thinkingParamFor(model, level string) map[string]any {
	return agent.ThinkingParamFor(model, level)
}

// StartStream 发起流式对话:SSE 增量(正文 + 思考内容)通过 "chat:stream" 事件推送。
// 可被 StopStream 取消;取消时前端已处理消息状态,Go 端不再补发 error。
// defaultAPIServer 未配置 API 地址时的兜底(settings 默认值与各处请求共用,只此一处字面量)
const defaultAPIServer = "https://api.deepseek.com/v1"

// apiBaseURL 取请求用的 API 根地址:去空白与尾斜杠,空则回落默认地址。
// 主对话 / 协同 agent / 标题生成 / 手动压缩一律走这里,别各自 TrimRight + 兜底。
func apiBaseURL(cfg Settings) string {
	base := strings.TrimRight(strings.TrimSpace(cfg.APIServer), "/")
	if base == "" {
		return defaultAPIServer
	}
	return base
}

func (a *App) StartStream(req StreamRequest) {
	attachHistoryPaths(req.History)
	cfg := a.loadSettings()
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		a.emitStream(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: "未配置 API 密钥,请先在设置中填写"})
		return
	}

	baseURL := apiBaseURL(cfg)
	model := resolveModel(req.Model, cfg)
	if model == "" {
		a.emitStream(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: "未配置模型,请先在设置中添加"})
		return
	}

	// 恢复对话时下拉框没有切换事件,协同启动也需要读到本次真实选择。
	mode := req.PermissionMode
	if mode == "" {
		mode = cfg.PermissionMode
	}
	a.SetConversationPermission(req.ConvId, mode)
	a.SetConversationModel(req.ConvId, model)
	// 思考强度同理:协同 agent「跟随主对话的思考强度」时要在后端读到它(见 collab_run.go)
	a.SetConversationThinking(req.ConvId, req.Thinking)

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
	a.restoreLoop(&req)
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
	baseURL := apiBaseURL(cfg)

	prompt := promptText("meta", map[string]any{"Text": text})

	reply, err := callLLM(baseURL, apiKey, model, prompt, nil, cfg.TitleThinking)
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
