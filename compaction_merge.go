package main

import (
	"context"
	"strings"

	"felix/agent"
)

/* ---------------- 摘要块的拼接式更新(缓存友好) ----------------
 *
 * 摘要块紧跟在 system prompt 之后,属于请求的稳定前缀:它的文本一旦变化,
 * 该位置之后的内容(全部历史)在 prompt cache 里就会全部 miss。
 *
 * 早期实现每次压缩都把「旧摘要 + 本次压缩块」交给模型重新生成一段摘要,
 * 措辞必然不同 → 每次压缩都等于把缓存前缀打断一次。这里改成追加式:
 *   - 旧摘要的字节原样保留,新一段摘要追加在尾部(带固定小标题);
 *   - 只有拼接后超过 summaryRollupChars 时才做一次「整体重写」,把多段
 *     摘要合并成一段(低频,代价可接受);
 *   - 本次摘要生成失败时保留旧摘要原样,信息不丢。
 *
 * 这样绝大多数压缩只让缓存前缀在「尾部新增段」处断开,已命中部分继续命中。
 */

// compactionAppendHeader 追加段的小标题(固定文本,不随次数变化)。
const compactionAppendHeader = "【更早对话的压缩摘要】"

// summaryText 取出摘要块消息的正文(去掉固定前缀标记)。
func summaryText(m map[string]any) string {
	c, _ := m["content"].(string)
	return strings.TrimSpace(strings.TrimPrefix(c, agent.SummaryMsgPrefix))
}

// compactStopAt 计算阶段②(整块移除 + 摘要重写)的停止线。
//
// 历史问题:早期这里写成「最多只压到阈值线 × 95%」(clear_at_least 语义),
// 由 compactTargetRatio(0.6) 算出的 target 被顶回 0.95×阈值线,于是
// compactTargetRatio 完全失效。停止线贴着阈值线意味着「压到刚好低于触发线
// 5%」,而一轮工具往返轻松上千 token,压完一两轮立刻再次越线,只能连压第二次——.
// 日志实证(ctx-2026-10-28,对话 ws-1793197172663039200):23:03:05 摘要压缩
// (removed=2, 13980ms)后 34 秒,23:03:39 又压一次(removed=131, 5ms)。
// 两次压缩各重写一次 system 之后的前缀,各吃一次全量 cache miss
// (214114 + 115412 = 32.9 万 token),压一次的成本付了两遍。
//
// 现在直接返回 target(阈值线 × compactTargetRatio),一次压到位:
// 免费裁剪(阶段①)就把占用压到 target 以内时,阶段② 的 remain <= stopAt
// 判断同样会立刻 break、不调模型重写摘要——clear_at_least 的设计意图由
// 阶段② 的循环条件天然满足,不需要再把目标线上抬。
func compactStopAt(_ context.Context, target int) int {
	return target
}

// mergeCompactionSummary 生成新的摘要块:旧摘要原文保留 + 本次压缩块追加。
// 超过 summaryRollupChars 时整体重写(把多段摘要再压成一段)。
func (a *App) mergeCompactionSummary(ctx context.Context, baseURL, apiKey, model, oldSummary string, blocks []map[string]any) string {
	oldSummary = strings.TrimSpace(oldSummary)
	add := strings.TrimSpace(a.buildCompactionSummary(ctx, baseURL, apiKey, model, blocks))
	if oldSummary == "" {
		return add
	}
	if add == "" {
		// 本次摘要生成失败:旧摘要原样保留(信息不丢,缓存前缀也不动)
		return oldSummary
	}
	merged := oldSummary + "\n\n" + compactionAppendHeader + "\n" + add
	if len([]rune(merged)) <= summaryRollupChars {
		return merged
	}
	// 超长:把多段摘要整体重写成一段(单次模型调用;失败则保留拼接结果)
	shrunk := strings.TrimSpace(a.buildCompactionSummary(ctx, baseURL, apiKey, model, []map[string]any{
		{"role": "user", "content": merged},
	}))
	if shrunk == "" {
		return merged
	}
	return shrunk
}
