package main

import (
	"encoding/json"
	"os"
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
	Thinking  bool      `json:"thinking"` // 思考模式开关(agent 循环暂不使用)
}

type Usage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	CacheHitTokens   int `json:"cacheHitTokens"`
	CacheMissTokens  int `json:"cacheMissTokens"`
}

// StreamAttachment 展示类工具(show_files)产生的附件
// 前端渲染在回复气泡末尾,用户可另存到其他位置

type StreamAttachment struct {
	Path  string `json:"path"`            // 文件绝对路径
	Name  string `json:"name"`            // 文件名
	Size  int64  `json:"size"`            // 字节数
	Group string `json:"group,omitempty"` // 分组名(可选,同一批文件共享)
	Intro string `json:"intro,omitempty"` // 介绍(可选,同一批文件共享)
}

type StreamEvent struct {
	Kind         string `json:"kind"` // "start" | "chunk" | "tool_call" | "tool_result" | "tool_ask" | "loop_detected" | "done" | "error"
	ConvId       string `json:"convId"`
	RequestId    string `json:"requestId"`
	Model        string `json:"model"`
	Delta        string `json:"delta,omitempty"`        // 正文增量
	ThinkDelta   string `json:"thinkDelta,omitempty"`   // 思考内容增量
	Content      string `json:"content,omitempty"`      // done:完整正文
	ThinkContent string `json:"thinkContent,omitempty"` // done:完整思考内容
	Error        string `json:"error,omitempty"`
	Usage        *Usage `json:"usage,omitempty"`
	FirstMs      int64  `json:"firstMs,omitempty"`
	TotalMs      int64  `json:"totalMs,omitempty"`
	/* ---- agent 工具调用事件字段 ---- */
	CallId      string             `json:"callId,omitempty"`      // 工具调用 id
	Tool        string             `json:"tool,omitempty"`        // 工具名
	ToolLabel   string             `json:"toolLabel,omitempty"`   // MCP 工具可读原名(server / tool),供前端显示
	Args        string             `json:"args,omitempty"`        // 工具参数(JSON 字符串)
	Result      string             `json:"result,omitempty"`      // 工具执行结果
	Round       int                `json:"round,omitempty"`       // 工具循环轮次
	Attachments []StreamAttachment `json:"attachments,omitempty"` // 展示类工具的附件
}

const streamEventTopic = "chat:stream"

func (a *App) emitStream(ev StreamEvent) {
	if a.emitHook != nil {
		a.emitHook(ev)
		return
	}
	runtime.EventsEmit(a.ctx, streamEventTopic, ev)
}

/* 思考模式:不再向请求注入思考参数。
 * 此前按模型名关键词(deepseek/glm/kimi/qwen/o1 等)注入 thinking /
 * reasoning_effort 等参数,但第三方网关/中转(如 deepseek-v4-flash)的
 * 上游普遍不识别这些参数,直接返回 400 导致"模型未返回内容"。
 * 思考行为交由模型自身(如 deepseek-reasoner 自动思考)控制,
 * reasoning_content 解析保留,思考内容照常展示。 */
func thinkingParamFor(model string, on bool) map[string]any {
	return nil
}

// StartStream 发起流式对话:SSE 增量(正文 + 思考内容)通过 "chat:stream" 事件推送。
// 可被 StopStream 取消;取消时前端已处理消息状态,Go 端不再补发 error。
func (a *App) StartStream(req StreamRequest) {
	cfg := a.loadSettings()
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		apiKey = os.Getenv("WRITING_CAT_API_KEY")
	}
	if apiKey == "" {
		a.emitStream(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: "未配置 API 密钥,请先在设置中填写"})
		return
	}

	baseURL := strings.TrimRight(cfg.APIServer, "/")
	if baseURL == "" {
		baseURL = os.Getenv("WRITING_CAT_BASE_URL")
	}
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}
	model := resolveModel(req.Model, cfg)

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
		apiKey = os.Getenv("WRITING_CAT_API_KEY")
	}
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
