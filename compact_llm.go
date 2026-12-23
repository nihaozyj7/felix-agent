package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"felix/compact"
)

/* ================= 压缩子 agent 的模型调用适配 =================
 *
 * compact 包只定义 LLM 接口,协议细节留在这里:非流式 /chat/completions、
 * 带上 tools、把返回的 assistant 消息原样交回去(子 agent 循环直接追加进 messages)。
 * 不设 max_tokens:压缩的输出长度由提示词里的字数上限约束(用户明确要求
 * 「不设预算,上限由提示词决定」)。
 */

var (
	compactClientOnce sync.Once
	compactClient     *http.Client
)

// sharedCompactClient 压缩调用专用客户端:单次请求可能跑很久(大段读取 + 长输出),
// 超时给足 15 分钟;真正的刹车是用户取消(ctx)与子 agent 的停滞检测。
func sharedCompactClient() *http.Client {
	compactClientOnce.Do(func() {
		compactClient = &http.Client{Timeout: 15 * time.Minute}
	})
	return compactClient
}

// compactModelLLM 把一次 LLM 调用适配成 compact.LLM。
// 压缩调用一律关闭思考:思考 token 对「整理已有历史」没有贡献,却实测让单次
// 调用从 ~1s 涨到 ~1.5s、输出 token 翻倍(compactlab 对照实验)。
type compactModelLLM struct {
	baseURL  string
	apiKey   string
	model    string
	thinking string
	client   *http.Client
	// extra 覆盖请求体里的可选参数(测试注入关思考断言用);nil 时按 model 自动下发
	extra map[string]any
}

// Chat 发起一次带工具的对话,返回可直接回填的 assistant 消息与解析后的调用。
func (c *compactModelLLM) Chat(ctx context.Context, system string, messages []map[string]any, tools []map[string]any, maxTokens int) (compact.Response, error) {
	msgs := make([]map[string]any, 0, len(messages)+1)
	if strings.TrimSpace(system) != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": system})
	}
	msgs = append(msgs, messages...)
	body := map[string]any{"model": c.model, "messages": msgs, "stream": false}
	if tp := thinkingParamFor(c.model, firstNonEmpty(c.thinking, thinkingOff)); tp != nil {
		for k, v := range tp {
			body[k] = v
		}
	}
	for k, v := range c.extra {
		body[k] = v
	}
	if maxTokens > 0 {
		body["max_tokens"] = maxTokens
	}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return compact.Response{}, err
	}
	base := strings.TrimRight(strings.TrimSpace(c.baseURL), "/")
	if base == "" {
		return compact.Response{}, fmt.Errorf("未配置 API 地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return compact.Response{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	client := c.client
	if client == nil {
		client = sharedCompactClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return compact.Response{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return compact.Response{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return compact.Response{}, fmt.Errorf("压缩模型调用失败(http %d):%s", resp.StatusCode, truncate(string(data), 300))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return compact.Response{}, fmt.Errorf("解析模型响应失败:%v", err)
	}
	if len(parsed.Choices) == 0 {
		return compact.Response{}, fmt.Errorf("压缩模型返回空 choices")
	}
	msg := parsed.Choices[0].Message
	assistant := map[string]any{"role": "assistant", "content": msg.Content}
	out := compact.Response{
		Message:          assistant,
		PromptTokens:     parsed.Usage.PromptTokens,
		CompletionTokens: parsed.Usage.CompletionTokens,
	}
	if len(msg.ToolCalls) > 0 {
		raw := make([]map[string]any, 0, len(msg.ToolCalls))
		calls := make([]compact.ToolCall, 0, len(msg.ToolCalls))
		for i, tc := range msg.ToolCalls {
			id := tc.ID
			if strings.TrimSpace(id) == "" {
				id = fmt.Sprintf("call_%d", i)
			}
			typ := tc.Type
			if typ == "" {
				typ = "function"
			}
			raw = append(raw, map[string]any{
				"id":   id,
				"type": typ,
				"function": map[string]any{
					"name":      tc.Function.Name,
					"arguments": tc.Function.Arguments,
				},
			})
			calls = append(calls, compact.ToolCall{ID: id, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
		}
		assistant["tool_calls"] = raw
		out.ToolCalls = calls
	}
	return out, nil
}

func (cfg Settings) compactionThinking(model string) string {
	if model == cfg.CompactModel {
		return cfg.CompactThinking
	}
	return thinkingOff
}
