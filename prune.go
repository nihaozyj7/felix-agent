package main

import (
	"strconv"
	"strings"

	"felix/agent"
)

/* ---------------- 旧工具结果的就地占位化 ----------------
 *
 * 早期实现(dropToolRoundTrips)把「assistant(tool_calls) + 紧随的 tool 结果」
 * 整组删掉:省 token,但有两个副作用——模型失去「我做过什么」的行动痕迹,
 * 且一旦漏删半组就会产生非法消息序列(assistant.tool_calls 与 tool 必须成对)。
 *
 * 这里改成占位化:保留 assistant(tool_calls) 与 tool 消息本身(结构与 tool_call_id
 * 关系不变),只把 tool 正文换成一两行占位——原体积 + 开头结论 + 完整输出的缓存路径
 * (需要细节时可按路径 read 取回)。太短的结果不动:省不下多少还可能丢关键结论。
 */

const (
	// pruneMinChars tool 正文短于该字符数时不做占位化(收益太小)
	pruneMinChars = 300
	// pruneFirstLineChars 占位文本里保留的开头一行长度上限
	pruneFirstLineChars = 200
	// prunePlaceholderPrefix 占位文本的固定前缀:用来识别「已由本层占位化过」,
	// 避免同一消息被再次占位化(二次占位会让 removedMsgs 重复计数,
	// 还会把原占位里的缓存路径行改写成短首行)
	prunePlaceholderPrefix = "[旧工具结果已清理:"
)

// estMsg 估算单条消息的 token 数(工具函数)。
func estMsg(m map[string]any) int { return agent.EstimateMessagesTokens([]map[string]any{m}) }

// turnHasToolCalls 判断回合内是否存在带 tool_calls 的 assistant 消息。
func turnHasToolCalls(turn []map[string]any) bool {
	for _, m := range turn {
		if role, _ := m["role"].(string); role == "assistant" {
			if _, has := m["tool_calls"]; has {
				return true
			}
		}
	}
	return false
}

// firstNonEmptyLine 返回第一行非空内容(占位文本里保留结论用)。
func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

// toolResultPlaceholder 生成 tool 消息的占位文本:体积 + 开头一行 + 缓存路径。
func toolResultPlaceholder(content string) string {
	var sb strings.Builder
	sb.WriteString(prunePlaceholderPrefix + "原 ")
	sb.WriteString(strconv.Itoa(countLines(content)))
	sb.WriteString(" 行 / ")
	sb.WriteString(strconv.Itoa(len([]rune(content))))
	sb.WriteString(" 字符]")
	if first := firstNonEmptyLine(content); first != "" {
		sb.WriteString("\n开头:")
		sb.WriteString(truncate(first, pruneFirstLineChars))
	}
	// 完整输出若已落盘,把路径带上:压缩后仍能按需 read 取回原文
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, agent.ToolCachePathPrefix) {
			sb.WriteString("\n")
			sb.WriteString(line)
			break
		}
	}
	return sb.String()
}

// isPrunedPlaceholder 判断 tool 正文是否已被本层占位化过。
func isPrunedPlaceholder(content string) bool {
	return strings.HasPrefix(strings.TrimSpace(content), prunePlaceholderPrefix)
}

// pruneToolResults 就地占位化回合内的旧工具结果。
// 返回:新回合(占位后的消息)、省下的估算 token、被占位化前的原始消息
// (供摘要索引 collectToolCachePaths 与覆盖计数使用)。
// 回合里没有 assistant(tool_calls) 结构时(旧格式/异常历史)回退为整组删除,
// 保证发出的消息序列始终合法。
func pruneToolResults(turn []map[string]any) (kept []map[string]any, saved int, pruned []map[string]any) {
	if !turnHasToolCalls(turn) {
		kept, dropped := dropToolRoundTrips(turn)
		return kept, agent.EstimateMessagesTokens(dropped), dropped
	}
	kept = make([]map[string]any, 0, len(turn))
	for _, m := range turn {
		role, _ := m["role"].(string)
		content, _ := m["content"].(string)
		// 已被微压缩或本层占位过的跳过:再裁一次会把占位里的缓存路径行改写成
		// 短首行,还会让 removedMsgs 对同一消息重复计数(曾致重组负容量 panic)
		if role != "tool" || len([]rune(content)) < pruneMinChars || agent.IsMicrocompacted(content) || isPrunedPlaceholder(content) {
			kept = append(kept, m)
			continue
		}
		clone := make(map[string]any, len(m))
		for k, v := range m {
			clone[k] = v
		}
		clone["content"] = toolResultPlaceholder(content)
		delta := estMsg(m) - estMsg(clone)
		if delta <= 0 {
			kept = append(kept, m)
			continue
		}
		kept = append(kept, clone)
		pruned = append(pruned, m)
		saved += delta
	}
	return kept, saved, pruned
}
