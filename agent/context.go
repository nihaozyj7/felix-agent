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
// 身份骨架来自可编辑片段 prompts/identity.md,记忆与 skill 索引经
// host.SystemContext 注入,引擎不感知其实现。
func BuildAgentSystem(cfg Config, ws string, host Host) string {
	lang := strings.TrimSpace(cfg.Language)
	if lang == "" {
		lang = "中文"
	}
	var sb strings.Builder
	sb.WriteString(cfg.prompt(PromptIdentity, map[string]any{"Workspace": ws, "Language": lang}))
	sb.WriteString("\n\n")
	if extra := host.SystemContext(ws); extra != "" {
		sb.WriteString(extra)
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

/* ---------------- 工具附图(view_image) ---------------- */

// visionAttachMessage 把工具附带的图片打包成一条 user vision 消息:
// 前置一句说明,随后是各图片的 image_url part。
func visionAttachMessage(images []VisionImage) map[string]any {
	names := make([]string, 0, len(images))
	for _, img := range images {
		names = append(names, img.Name)
	}
	text := "以下是本次调用附加的图片内容(仅本次可见):" + strings.Join(names, "、")
	return userMessageWithImages(text, images)
}

// visionImagePlaceholder 图片降级后的文本消息:只保留图片地址,
// 模型据此知道「这里曾有图片」,需要再次查看时重新调用工具。
func visionImagePlaceholder(images []VisionImage) map[string]any {
	items := make([]string, 0, len(images))
	for _, img := range images {
		items = append(items, "- "+img.Name)
	}
	text := "[图片已从上下文移除(图片不持久保存),以下是图片地址,需要时再次调用 view_image 查看]\n" + strings.Join(items, "\n")
	return map[string]any{"role": "user", "content": text}
}

/* ---------------- 消息 token 估算 ---------------- */

// EstimateImageTokens 单张图片的粗略 token 估值(按常见 1024×1024 高细节图约 1105
// token 取整)。图片无法按字符估算,不单独计数会让附图后的预算检查严重偏低。
const EstimateImageTokens = 1024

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
// vision 数组型 content(text part + image_url part)按 part 分别计入:
// 文本部分照常加权,图片部分按 estimateImageTokens 固定估值,避免附图后严重低估。
func EstimateMessagesTokens(messages []map[string]any) int {
	total := 0
	for _, m := range messages {
		switch c := m["content"].(type) {
		case string:
			total += estimateTextTokens(c)
		case []map[string]any:
			for _, part := range c {
				switch part["type"] {
				case "text":
					if s, ok := part["text"].(string); ok {
						total += estimateTextTokens(s)
					}
				case "image_url":
					total += EstimateImageTokens
				}
			}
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

// EstimateToolSchemasTokens 粗估工具 schema 的 token(每轮请求都会携带,
// 与 system prompt 一样属于「固定开销」)。递归统计所有字符串键与值。
func EstimateToolSchemasTokens(schemas []map[string]any) int {
	total := 0
	for _, s := range schemas {
		total += estimateValueTokens(s)
	}
	return total
}

// estimateValueTokens 递归估算任意 JSON 结构(字符串/对象/数组)的 token。
func estimateValueTokens(v any) int {
	switch t := v.(type) {
	case string:
		return estimateTextTokens(t)
	case map[string]any:
		n := 0
		for k, vv := range t {
			n += estimateTextTokens(k) + estimateValueTokens(vv)
		}
		return n
	case []any:
		n := 0
		for _, vv := range t {
			n += estimateValueTokens(vv)
		}
		return n
	case nil:
		return 0
	default: // 数字/布尔等
		return 1
	}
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
