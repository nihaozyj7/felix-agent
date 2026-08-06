package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

/* ================= 流式对话(SSE → EventsEmit,支持思考过程与取消) ================= */

type StreamRequest struct {
	Prompt    string    `json:"prompt"`
	History   []ChatMsg `json:"history"`
	Model     string    `json:"model"`
	ConvId    string    `json:"convId"`
	RequestId string    `json:"requestId"`
	Thinking  bool      `json:"thinking"` // 思考模式开关
}

type Usage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	CacheHitTokens   int `json:"cacheHitTokens"`
	CacheMissTokens  int `json:"cacheMissTokens"`
}

type StreamEvent struct {
	Kind        string `json:"kind"` // "start" | "chunk" | "done" | "error"
	ConvId      string `json:"convId"`
	RequestId   string `json:"requestId"`
	Model       string `json:"model"`
	Delta       string `json:"delta,omitempty"`       // 正文增量
	ThinkDelta  string `json:"thinkDelta,omitempty"`  // 思考内容增量
	Content     string `json:"content,omitempty"`     // done:完整正文
	ThinkContent string `json:"thinkContent,omitempty"` // done:完整思考内容
	Error       string `json:"error,omitempty"`
	Usage       *Usage `json:"usage,omitempty"`
	FirstMs     int64  `json:"firstMs,omitempty"`
	TotalMs     int64  `json:"totalMs,omitempty"`
}

const streamEventTopic = "chat:stream"

func (a *App) emitStream(ev StreamEvent) {
	runtime.EventsEmit(a.ctx, streamEventTopic, ev)
}

/* 思考模式参数字典:按模型名关键词匹配主流供应商的请求体参数 */
var thinkingParamRules = []struct {
	Keys  []string
	Param string
	Value func(on bool) any
}{
	// OpenAI o3/o4/gpt-5 等:reasoning_effort(none 关闭思考)
	{Keys: []string{"o1", "o3", "o4", "gpt-5"}, Param: "reasoning_effort", Value: func(on bool) any {
		if on {
			return "medium"
		}
		return "none"
	}},
	// DeepSeek V4 等:thinking.type(enabled/disabled)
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

	ctx, cancel := context.WithCancel(a.ctx)
	a.mu.Lock()
	a.streams[req.RequestId] = cancel
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.streams, req.RequestId)
		a.mu.Unlock()
	}()

	start := time.Now()
	var firstAt time.Time
	var buf, thinkBuf strings.Builder
	var usage Usage

	err := streamLLM(ctx, baseURL, apiKey, model, req.Prompt, req.History, req.Thinking,
		func(delta, thinkDelta string) {
			if thinkDelta != "" {
				thinkBuf.WriteString(thinkDelta)
				a.emitStream(StreamEvent{Kind: "chunk", ConvId: req.ConvId, RequestId: req.RequestId, ThinkDelta: thinkDelta})
			}
			if delta != "" {
				if firstAt.IsZero() {
					firstAt = time.Now()
				}
				buf.WriteString(delta)
				a.emitStream(StreamEvent{Kind: "chunk", ConvId: req.ConvId, RequestId: req.RequestId, Delta: delta})
			}
		},
		func(u Usage) {
			usage = u
		},
	)

	if err != nil {
		if ctx.Err() != nil {
			return // 用户主动停止,前端已处理
		}
		a.emitStream(StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: "模型调用失败:" + err.Error()})
		return
	}

	a.emitStream(StreamEvent{
		Kind:        "done",
		ConvId:      req.ConvId,
		RequestId:   req.RequestId,
		Content:     buf.String(),
		ThinkContent: thinkBuf.String(),
		Usage:       &usage,
		FirstMs:     firstAt.Sub(start).Milliseconds(),
		TotalMs:     time.Since(start).Milliseconds(),
	})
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

// streamLLM 发送 stream:true 请求,解析 SSE 行;按思考开关注入供应商参数。
func streamLLM(ctx context.Context, baseURL, apiKey, model, prompt string, history []ChatMsg, thinking bool,
	onChunk func(delta, thinkDelta string), onUsage func(u Usage)) error {

	messages := make([]ChatMsg, 0, len(history)+1)
	for _, m := range history {
		if m.Role != "user" && m.Role != "assistant" && m.Role != "system" {
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		messages = append(messages, m)
	}
	messages = append(messages, ChatMsg{Role: "user", Content: prompt})

	body := map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   true,
	}
	if tp := thinkingParamFor(model, thinking); tp != nil {
		for k, v := range tp {
			body[k] = v
		}
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	client := &http.Client{Timeout: 300 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(data), 300))
	}

	type sseChunk struct {
		Choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				Thinking         string `json:"thinking"`
			} `json:"delta"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens          int `json:"prompt_tokens"`
			CompletionTokens      int `json:"completion_tokens"`
			PromptCacheHitTokens  int `json:"prompt_cache_hit_tokens"`
			PromptCacheMissTokens int `json:"prompt_cache_miss_tokens"`
			CacheHitTokens        int `json:"cache_hit_tokens"`
			CacheMissTokens       int `json:"cache_miss_tokens"`
			PromptTokensDetails   *struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(trimmed, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk sseChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue // 跳过无法解析的行
		}
		if len(chunk.Choices) > 0 {
			d := chunk.Choices[0].Delta
			think := d.ReasoningContent
			if think == "" {
				think = d.Thinking
			}
			if think != "" {
				onChunk("", think)
			}
			if d.Content != "" {
				onChunk(d.Content, "")
			}
		}
		if chunk.Usage != nil {
			// 缓存命中/未命中:兼容多种供应商字段格式
			// 1) DeepSeek:prompt_cache_hit_tokens / prompt_cache_miss_tokens
			// 2) 部分 OpenAI 兼容网关:cache_hit_tokens / cache_miss_tokens
			// 3) OpenAI 风格:prompt_tokens_details.cached_tokens(命中),未命中 = prompt - 命中
			hit := chunk.Usage.PromptCacheHitTokens
			miss := chunk.Usage.PromptCacheMissTokens
			if hit == 0 && miss == 0 {
				hit = chunk.Usage.CacheHitTokens
				miss = chunk.Usage.CacheMissTokens
			}
			if hit == 0 && miss == 0 && chunk.Usage.PromptTokensDetails != nil {
				hit = chunk.Usage.PromptTokensDetails.CachedTokens
				miss = chunk.Usage.PromptTokens - hit
				if miss < 0 {
					miss = 0
				}
			}
			onUsage(Usage{
				PromptTokens:     chunk.Usage.PromptTokens,
				CompletionTokens: chunk.Usage.CompletionTokens,
				CacheHitTokens:   hit,
				CacheMissTokens:  miss,
			})
		}
	}
	return scanner.Err()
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
