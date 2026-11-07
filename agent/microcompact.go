package agent

import (
	"fmt"
	"strings"
)

/* ---------------- 旧工具结果常态化微压缩 ---------------- */

// 长任务里工具结果是上下文消耗的最大头,而它们的价值随轮次快速衰减:
// 三轮之后,模型要的多半是「结论」而不是那份 200 行文件内容。
// 与其等上下文接近阈值才整段摘要(要调模型、花钱、且信息被改写),
// 不如把「最近 microCompactKeepRounds 轮之外」的旧工具正文就地换成一行占位:
// 不删消息(assistant.tool_calls 与 tool 结果必须成对才合法)、不调模型、
// 调用参数仍完整留在 tool_calls 里,模型需要原文时按参数重新调用即可。
//
// 这是 Claude Code 的 microcompact / tool-result clearing 思路,与根包
// compactMessages 阶段①(压缩触发时才裁剪)互补:本层常态化提前压,
// 让昂贵的摘要压缩尽量不触发。
const (
	// microCompactKeepRounds 最近多少轮的工具结果保持完整不动
	microCompactKeepRounds = 6
	// microCompactMinBatch 积压多少条旧工具结果才整批清理一次。
	// 每轮都改消息前缀会让 prompt cache 整体失效(前缀一变后续全部重算),
	// 低频批量清理反而比逐轮清理更省 token。
	microCompactMinBatch = 3
	// microCompactMinRunes 小于该长度的结果不值得占位(占位文本自身也要占几十字)
	microCompactMinRunes = 400
	// microCompactMaxPlaceholderRunes 占位文本的字符上限
	microCompactMaxPlaceholderRunes = 240
	// microCompactMark 占位文本前缀:用于识别「已清理」,避免重复处理
	microCompactMark = "【旧工具结果已清理】"
)

// pruneOldToolResults 把 msgs[:upto] 中过长的 tool 正文换成一行占位。
// 只处理 role == "tool" 的消息,其余消息原样不动。
// 候选不足 minBatch 时不做任何修改(返回 0),以免高频改动前缀。
// 返回:pruned 实际占位化的条数;savedRunes 估算节省的字符数。
func pruneOldToolResults(msgs []map[string]any, upto, minBatch int) (pruned, savedRunes int) {
	if upto > len(msgs) {
		upto = len(msgs)
	}
	if minBatch < 1 {
		minBatch = 1
	}
	// 先建 tool_call_id → 调用摘要(工具名 + 参数),占位文本靠它告诉模型「怎么取回」
	labels := make(map[string]string)
	for i := 0; i < upto; i++ {
		tcs, ok := msgs[i]["tool_calls"].([]ToolCall)
		if !ok {
			continue
		}
		for _, tc := range tcs {
			labels[tc.ID] = toolCallLabel(tc.Function.Name, tc.Function.Arguments)
		}
	}

	type cand struct {
		idx  int
		text string
	}
	var cands []cand
	total := 0
	for i := 0; i < upto; i++ {
		if role, _ := msgs[i]["role"].(string); role != "tool" {
			continue
		}
		content, _ := msgs[i]["content"].(string)
		if strings.HasPrefix(content, microCompactMark) {
			continue // 已清理过
		}
		if len([]rune(content)) <= microCompactMinRunes {
			continue
		}
		id, _ := msgs[i]["tool_call_id"].(string)
		label := labels[id]
		if label == "" {
			label = "工具调用"
		}
		ph := oldResultPlaceholder(label, content)
		cands = append(cands, cand{idx: i, text: ph})
		total += len([]rune(content)) - len([]rune(ph))
	}
	if len(cands) < minBatch {
		return 0, 0
	}
	for _, c := range cands {
		msgs[c.idx]["content"] = c.text
	}
	return len(cands), total
}

// toolCallLabel 生成「工具名 + 参数摘要」,用于占位文本里提示如何复现调用。
func toolCallLabel(name, args string) string {
	args = strings.Join(strings.Fields(args), " ")
	if r := []rune(args); len(r) > 80 {
		args = string(r[:80]) + "…"
	}
	if args == "" || args == "{}" {
		return name
	}
	return name + " " + args
}

// oldResultPlaceholder 生成一个旧工具结果的占位文本:说明工具与参数、原始大小、
// 首行线索(通常已足够确认结果是否还相关),并提示需要时重新调用。
func oldResultPlaceholder(label, content string) string {
	body := strings.TrimSpace(content)
	first := body
	if i := strings.IndexByte(body, '\n'); i >= 0 {
		first = body[:i]
	}
	first = strings.TrimSpace(first)
	if r := []rune(first); len(r) > 80 {
		first = string(r[:80]) + "…"
	}
	ph := fmt.Sprintf("%s%s → 输出 %d 字符,首行:%s。需要原文请按上面参数重新调用该工具。",
		microCompactMark, label, len([]rune(content)), first)
	if r := []rune(ph); len(r) > microCompactMaxPlaceholderRunes {
		ph = string(r[:microCompactMaxPlaceholderRunes]) + "…"
	}
	return ph
}
