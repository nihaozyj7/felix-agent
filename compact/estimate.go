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

// EstimateMessagesTokens 粗估消息序列的 token(含 tool_calls 参数)。
func EstimateMessagesTokens(messages []map[string]any) int {
	total := 0
	for _, m := range messages {
		if s, ok := m["content"].(string); ok {
			total += estimateTextTokens(s)
		}
		if arr, ok := m["tool_calls"].([]map[string]any); ok {
			for _, tc := range arr {
				if fn, ok := tc["function"].(map[string]any); ok {
					if name, ok := fn["name"].(string); ok {
						total += estimateTextTokens(name)
					}
					if args, ok := fn["arguments"].(string); ok {
						total += estimateTextTokens(args)
					}
				}
			}
		}
	}
	return total
}

// CountRunes 统计字符数(用于占位判定)。
func CountRunes(s string) int { return len([]rune(s)) }

// hasToolCalls 判断 assistant 消息是否带工具调用。
func hasToolCalls(m map[string]any) bool {
	_, ok := m["tool_calls"]
	return ok
}

// contentString 取消息正文(非字符串视为空)。
func contentString(m map[string]any) string {
	s, _ := m["content"].(string)
	return s
}

// isBlank 判断字符串是否全为空白。
func isBlank(s string) bool { return strings.TrimSpace(s) == "" }
