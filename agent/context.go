package agent

import "strings"

/* ---------------- 上下文构建(消息组装 + system prompt) ---------------- */

const (
	// DefaultContextTokens 兜底上下文上限(宿主解析 auto 后传入,此处仅防未传)。
	DefaultContextTokens = 131072
	// SummaryMsgPrefix 摘要消息的 content 前缀:用于识别,摘要块永不被再次压缩。
	SummaryMsgPrefix = "(上下文摘要,由旧对话压缩而来)"
)

// ToolCall 模型返回的一个工具调用。
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// BuildAgentSystem 构建 agent 模式 system prompt(稳定前缀,利于缓存)。
// 记忆与 skill 索引经 host.SystemContext 注入,引擎不感知其实现。
func BuildAgentSystem(cfg Config, ws string, host Host) string {
	var sb strings.Builder
	sb.WriteString("你是 Bee，一只忙碌又专业的小蜜蜂对话助手！\n")
	if ws != "" {
		sb.WriteString("- 当前工作区: " + ws + "\n")
		sb.WriteString("- 你拥有工作区的所有权限，请记得在文件更新后把他们展示出来！\n")
	}
	lang := strings.TrimSpace(cfg.Language)
	if lang == "" {
		lang = "中文"
	}
	sb.WriteString("- 请始终使用「" + lang + "」回复。\n\n")
	if extra := host.SystemContext(ws); extra != "" {
		sb.WriteString(extra)
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}

// BuildAgentMessages 组装 agent 请求消息序列:
// [摘要块(若有)] + [未覆盖历史(跳过 compactedCount 条)] + [当前 prompt],
// 末尾整体合并相邻 user 消息,保证发给模型的序列 user/assistant 交替。
func BuildAgentMessages(history []ChatMsg, compactedSummary string, compactedCount int, prompt string) []map[string]any {
	return buildAgentMessages(history, compactedSummary, compactedCount, prompt, nil)
}

// BuildAgentMessagesWithImages 同 BuildAgentMessages,但支持图片:
// 当 visionImages 非空时,最后一条 user 消息的 content 用 OpenAI vision 数组
// (text part + image_url data URI),而不是纯文本。
func BuildAgentMessagesWithImages(history []ChatMsg, compactedSummary string, compactedCount int, prompt string, visionImages []VisionImage) []map[string]any {
	return buildAgentMessages(history, compactedSummary, compactedCount, prompt, visionImages)
}

// buildAgentMessages 消息组装共用实现。
func buildAgentMessages(history []ChatMsg, compactedSummary string, compactedCount int, prompt string, visionImages []VisionImage) []map[string]any {
	if compactedCount > 0 {
		if compactedCount >= len(history) {
			history = nil
		} else {
			history = history[compactedCount:]
		}
	}
	messages := make([]map[string]any, 0, len(history)+4)
	if strings.TrimSpace(compactedSummary) != "" {
		messages = append(messages, map[string]any{"role": "user", "content": SummaryMsgPrefix + "\n" + compactedSummary})
	}
	for _, m := range history {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		// 用户显式携带的工具往返:assistant(content + tool_calls) + 紧随的 tool 结果。
		// content 为空(纯工具调用无正文)时也保留 assistant 消息;_carried 标记供
		// 压缩阶段识别(显式携带的往返不参与免费裁剪)。
		if m.Role == "assistant" && len(m.CarriedTools) > 0 {
			calls := make([]ToolCall, 0, len(m.CarriedTools))
			for _, tc := range m.CarriedTools {
				c := ToolCall{ID: tc.CallID, Type: "function"}
				c.Function.Name = tc.Tool
				c.Function.Arguments = tc.Args
				calls = append(calls, c)
			}
			messages = append(messages, map[string]any{
				"role":       "assistant",
				"content":    m.Content,
				"tool_calls": calls,
				"_carried":   true,
			})
			for _, tc := range m.CarriedTools {
				messages = append(messages, map[string]any{
					"role":         "tool",
					"tool_call_id": tc.CallID,
					"content":      tc.Content,
				})
			}
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		messages = append(messages, map[string]any{"role": m.Role, "content": m.Content})
	}
	messages = append(messages, userMessageWithImages(prompt, visionImages))
	return MergeAdjacentUsers(messages)
}

// userMessageWithImages 构造当前 prompt 对应的 user 消息:
// 有图片时 content 为 vision 数组(text + image_url),否则为纯文本。
func userMessageWithImages(prompt string, visionImages []VisionImage) map[string]any {
	if len(visionImages) == 0 {
		return map[string]any{"role": "user", "content": prompt}
	}
	parts := make([]map[string]any, 0, len(visionImages)+1)
	if strings.TrimSpace(prompt) != "" {
		parts = append(parts, map[string]any{"type": "text", "text": prompt})
	}
	for _, img := range visionImages {
		parts = append(parts, map[string]any{
			"type": "image_url",
			"image_url": map[string]any{
				"url": img.DataURI,
			},
		})
	}
	return map[string]any{"role": "user", "content": parts}
}

/* ---------------- 消息 token 估算 ---------------- */

// estimateTextTokens 按字符加权估算文本 token:
// 非 ASCII(中文等,1 字≈1 token)每字计 1;ASCII(约 4 字符≈1 token)按 ÷4 截断。
func estimateTextTokens(s string) int {
	cjk, ascii := 0, 0
	for _, r := range s {
		if r > 0x7f {
			cjk++
		} else {
			ascii++
		}
	}
	return cjk + ascii/4
}

// EstimateMessagesTokens 粗估消息 token:文本按字符加权,tool_calls 的参数 JSON 一并计入。
func EstimateMessagesTokens(messages []map[string]any) int {
	total := 0
	for _, m := range messages {
		if c, ok := m["content"].(string); ok {
			total += estimateTextTokens(c)
		}
		if tcRaw, ok := m["tool_calls"]; ok {
			switch arr := tcRaw.(type) {
			case []ToolCall:
				for _, tc := range arr {
					total += estimateTextTokens(tc.Function.Arguments)
				}
			case []any: // 防御:其他来源([]any 构建的 tool_calls)回退通用解析,避免静默低估
				for _, item := range arr {
					if mm, ok3 := item.(map[string]any); ok3 {
						if fn, ok4 := mm["function"].(map[string]any); ok4 {
							if args, ok5 := fn["arguments"].(string); ok5 {
								total += estimateTextTokens(args)
							}
						}
					}
				}
			}
		}
	}
	return total
}

// MergeAdjacentUsers 合并相邻的 user 消息(免费裁剪可能把回合裁到只剩 user、
// 前端 inContext 过滤导致连续 user、摘要块与首条未覆盖 user 相邻等),
// 保证发给模型的序列 user/assistant 交替,避免部分 API 拒绝连续 user。
// 仅当两条 user 消息的 content 都是纯文本时才合并;vision 数组等非纯文本
// content 不合并(直接追加),避免数组被字符串拼接破坏。
func MergeAdjacentUsers(msgs []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		if len(out) > 0 {
			last := out[len(out)-1]
			if lr, _ := last["role"].(string); lr == "user" {
				if cr, _ := m["role"].(string); cr == "user" {
					lc, lok := last["content"].(string)
					cc, cok := m["content"].(string)
					if lok && cok {
						last["content"] = lc + "\n\n" + cc
						continue
					}
				}
			}
		}
		out = append(out, m)
	}
	return out
}
