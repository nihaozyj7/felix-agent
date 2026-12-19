package agent

import (
	"fmt"
	"strings"
	"unicode/utf8"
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
// compactMessages 阶段①(压缩触发时才裁剪)互补。
//
// 调用契约(与「成本」强相关,改动前先看 agent/loop.go 的调用点):
// 本函数改写的是**历史前缀**,一旦改动,该轮 prompt cache 就从改动处起整段失效。
// 因此它只在「真实输入越过用户设置的压缩阈值」时被调用,并且每次调用都清到底
// (minBatch 传 1),靠清理后水位自然回落形成滞回,而不是高频啃小批。
const (
	// microCompactKeepRounds 最近多少轮的工具结果保持完整不动。
	// 取 15:给模型留足「刚才读过的文件」的完整印象,避免触发重读;
	// 同时 15 轮之外的旧正文基本只剩低价值的命令输出。
	microCompactKeepRounds = 15
	// microCompactMinRunes 小于该长度的结果不值得占位。
	// 取 800:占位文本自身要占几十字,几百字的旧结果换占位省不下几个 token,
	// 却要付出一次前缀失效的代价。
	microCompactMinRunes = 800
	// microCompactMaxPlaceholderRunes 占位文本的字符上限。
	// 取 400:除了工具名+参数摘要,还要塞得下落盘路径(见 toolCachePathPrefix),
	// 那条路径是「不重跑工具就能取回原文」的唯一线索,不能被截掉。
	microCompactMaxPlaceholderRunes = 400
	// ToolCachePathPrefix 工具结果落盘时写进正文的路径行前缀(根包 previewResult 写入)。
	// 微压缩占位时把这条路径保留下来,模型才能一次 read 取回完整输出——
	// 否则只能按参数重跑整个工具(实测单会话重复读同一文件 2037 次)。
	// 这是唯一常量:根包 context.go / prune.go 也引用它,不要在别处再写一份字面量。
	ToolCachePathPrefix = "[结果已保存] "
	// microCompactMark 占位文本前缀:用于识别「已清理」,避免重复处理
	microCompactMark = "【旧工具结果已清理】"
	// microCompactArgsMinRunes 调用参数超过该长度才瘦身成 "{}"。
	// 取 200:write/edit 一次携带整个文件正文是几十 KB 级的大头,
	// 而 read/grep 这类短参数清掉省不下多少,却要多改一处历史前缀。
	microCompactArgsMinRunes = 200
	// microCompactArgsEmpty 参数瘦身后的占位(合法 JSON 对象,部分服务端会解析历史参数)
	microCompactArgsEmpty = "{}"
)

// pruneOldToolResults 把 msgs[:upto] 中过长的 tool 正文换成一行占位,
// 并把「结果已占位」的那些调用的参数(args)一并瘦身成 "{}"。
// 除 tool 正文外,只改 assistant 消息里 tool_calls 的 arguments,消息结构不动。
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
		if utf8.RuneCountInString(content) <= microCompactMinRunes {
			continue
		}
		id, _ := msgs[i]["tool_call_id"].(string)
		label := labels[id]
		if label == "" {
			label = "工具调用"
		}
		ph := oldResultPlaceholder(label, content)
		cands = append(cands, cand{idx: i, text: ph})
		total += utf8.RuneCountInString(content) - utf8.RuneCountInString(ph)
	}
	if len(cands) < minBatch {
		return 0, 0
	}
	for _, c := range cands {
		msgs[c.idx]["content"] = c.text
	}
	/* 参数也是历史膨胀的大头:write/edit 一次携带整个文件正文,上百轮工具调用下来
	 * 是几十万字符级。结果既已占位,参数只留「工具名 + 摘要」(已在占位文本里)即可。
	 * 只清「结果本次被占位」的调用——结果仍完整保留时清掉参数会让原文无从追溯。 */
	prunedIDs := make(map[string]struct{}, len(cands))
	for _, c := range cands {
		if id, _ := msgs[c.idx]["tool_call_id"].(string); id != "" {
			prunedIDs[id] = struct{}{}
		}
	}
	if len(prunedIDs) > 0 {
		for i := 0; i < upto; i++ {
			tcs, ok := msgs[i]["tool_calls"].([]ToolCall)
			if !ok || len(tcs) == 0 {
				continue
			}
			next := make([]ToolCall, len(tcs))
			copy(next, tcs)
			changed := false
			for k := range next {
				if _, hit := prunedIDs[next[k].ID]; !hit {
					continue
				}
				n := utf8.RuneCountInString(next[k].Function.Arguments)
				if n > microCompactArgsMinRunes {
					next[k].Function.Arguments = microCompactArgsEmpty
					total += n - len(microCompactArgsEmpty)
					changed = true
				}
			}
			if changed {
				msgs[i]["tool_calls"] = next
			}
		}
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

// IsMicrocompacted 判断 tool 正文是否已被微压缩占位过(以 microCompactMark 开头)。
// 根包 prune.go 占位化前要据此跳过:已占位的文本再裁一次会丢掉行尾的缓存路径,
// 原文就再也取不回了。
func IsMicrocompacted(content string) bool {
	return strings.HasPrefix(strings.TrimSpace(content), microCompactMark)
}

// CachePathFromLine 从一行文本里取出工具结果缓存路径:要求以 ToolCachePathPrefix
// 开头,并剥掉 previewResult 写在路径后的「 (共 N 字符)」尺寸后缀。
//
// 根包 previewResult 是唯一写方,本函数是唯一读法——读取路径的地方(微压缩占位、
// 压缩索引、裁剪占位)一律调用它,不要各自 TrimPrefix:漏剥后缀会把
// 「C:\...\ab12.txt (共 9000 字符)」整串当路径交给模型,read 必然失败。
func CachePathFromLine(line string) (string, bool) {
	if !strings.HasPrefix(line, ToolCachePathPrefix) {
		return "", false
	}
	path := strings.TrimSpace(strings.TrimPrefix(line, ToolCachePathPrefix))
	if i := strings.Index(path, " (共"); i > 0 {
		path = strings.TrimSpace(path[:i])
	}
	if path == "" {
		return "", false
	}
	return path, true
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

	// 完整输出若已落盘,路径比首行线索更有用:它能让模型 read 一次就取回原文。
	cachePath := ""
	for _, line := range strings.Split(body, "\n") {
		if p, ok := CachePathFromLine(line); ok {
			cachePath = p
			break
		}
	}
	how := "需要原文请按上面参数重新调用该工具。"
	if cachePath != "" {
		how = "完整输出已落盘,直接 read 该路径即可取回(不必重跑工具):" + cachePath
	}

	// 首行线索是可选的:先算固定部分,剩余预算才留给它,保证路径一定完整。
	ph := fmt.Sprintf("%s%s → 输出 %d 字符。%s", microCompactMark, label, len([]rune(content)), how)
	if r := []rune(first); len(r) > 0 {
		room := microCompactMaxPlaceholderRunes - len([]rune(ph)) - len([]rune(",首行:"))
		if room > 8 {
			if len(r) > room {
				first = string(r[:room]) + "…"
			}
			ph = fmt.Sprintf("%s%s → 输出 %d 字符,首行:%s。%s",
				microCompactMark, label, len([]rune(content)), first, how)
		}
	}
	if r := []rune(ph); len(r) > microCompactMaxPlaceholderRunes {
		ph = string(r[:microCompactMaxPlaceholderRunes]) + "…"
	}
	return ph
}
