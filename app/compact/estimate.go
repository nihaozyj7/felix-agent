package compact

import "strings"

/* ================= 子 agent 自己的上下文估算 =================
 *
 * 与 agent 包的估算口径保持一致(CJK 1 字≈1 token,ASCII 约 4 字符≈1 token),
 * 但本包不依赖 agent 包:压缩引擎要能脱离桌面壳单独测试。
 */

// estimateTextTokens 按字符加权估算文本 token。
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

// EstimateImageTokens 单张图片的粗略 token 估值(与 agent.EstimateImageTokens 一致)。
// 本包看不到 agent 包(避免循环依赖),数值两边各自维护,改一处必须同步另一处。
const EstimateImageTokens = 1024

// EstimateMessagesTokens 粗估消息序列的 token(含 tool_calls 参数)。
// 口径必须与 agent.EstimateMessagesTokens 一致:content 支持纯文本与 vision 数组;
// tool_calls 支持 []map[string]any 与 []any 两种形态,并计入工具名 + 参数。
// 覆盖面别只留一种类型断言 —— 另一种形态会被静默漏算,压缩水位就偏后。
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
			case []map[string]any:
				for _, tc := range arr {
					total += estimateMapToolCall(tc)
				}
			case []any:
				for _, item := range arr {
					if tc, ok := item.(map[string]any); ok {
						total += estimateMapToolCall(tc)
					}
				}
			}
		}
	}
	return total
}

// estimateMapToolCall 统计单个 map 形态 tool_call 的工具名 + 参数 token。
func estimateMapToolCall(tc map[string]any) int {
	fn, ok := tc["function"].(map[string]any)
	if !ok {
		return 0
	}
	n := 0
	if name, ok := fn["name"].(string); ok {
		n += estimateTextTokens(name)
	}
	if args, ok := fn["arguments"].(string); ok {
		n += estimateTextTokens(args)
	}
	return n
}

// CountRunes 统计字符数(用于占位判定)。
func CountRunes(s string) int { return len([]rune(s)) }

// hasToolCalls 判断 assistant 消息是否带工具调用。
// contentString 取消息正文(非字符串视为空)。
func contentString(m map[string]any) string {
	s, _ := m["content"].(string)
	return s
}

// isBlank 判断字符串是否全为空白。
func isBlank(s string) bool { return strings.TrimSpace(s) == "" }
