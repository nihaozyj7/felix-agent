package main

import (
	"context"
	"strings"
	"time"

	"felix/ctxlog"
)

/* ---------------- 轮末压缩:每轮结束后把本轮并进会话摘要 ----------------
 *
 * 背景(要解决的是行为问题,不是省 token):模型在历史里能看到的只有
 * 「user 说一句 → assistant 输出一段同构总结」。它看不到自己实际调了几十次工具,
 * 于是把「本对话的常态是输出总结」当成范例,下一轮直接给总结而不做事。
 * 轮末压缩把这一整段同构分布换成一串不带口吻的事实条目,模仿对象随之消失。
 *
 * 触发:前端在一轮 done 之后调用(设置项 roundCompact 开启时),异步执行,
 * 不阻塞用户感知的回复。成功后前端把「已覆盖条数」写成全部历史,
 * 下一轮请求就只剩 system + 摘要 + 本轮用户消息。
 *
 * 安全约束:任何失败都必须返回空串。前端只在摘要非空时写回覆盖进度,
 * 返回空等于「本轮不压缩」,下一轮照旧带历史原文 —— 宁可多花 token,
 * 也不能因为摘要生成失败把历史抹掉。
 *
 * 与阈值压缩的分工(两者不是同一件事,别合并):
 *   - 阈值压缩(compaction):在工具调用回合内、每轮模型调用前判定上下文占用,
 *     越过用户阈值或可发送预算即触发,目的是「让任务能继续」——不压就超窗报错,
 *     当前这一轮直接失败。触发条件由 Agent 引擎持有,与设置项开关无关。
 *   - 轮末压缩(本文件):一轮任务已经结束、回复已交付之后才触发,目的是
 *     「保证下一轮的上下文质量」——把本轮原文换成摘要条目,抹掉同构总结范例。
 *     它是可选的(设置项 roundCompact),关掉不影响任何一轮能否跑完。
 *   两者的交集只有「摘要存在哪、怎么呈现」:都写进 compacted.summary,
 *   都靠 agent.SummaryBlock + EnsureSummaryAck 组装成摘要块 + 固定确认。
 */

const (
	// roundCompactManualChars 无工具调用的轻量轮次:本轮记录短于此值时机械追加,
	// 不调模型。一问一答类轮次占实际对话的相当一部分,用模型合并它们既慢又贵,
	// 而且机械追加保留的是原文,信息量更高。
	roundCompactManualChars = 1200
	// roundCompactManualLine 机械追加时单轮记录压成一行的长度上限。
	roundCompactManualLine = 400
	// roundCompactMaxTokens 摘要输出上限(与 compaction 段同一量级)。
	roundCompactMaxTokens = 2000
	// roundCompactTimeout 单轮摘要调用的独立超时:上游卡住不能把这条异步链路挂死。
	roundCompactTimeout = 45 * time.Second
	// manualRoundHeader 机械追加的落点小标题(固定文本,便于识别与去重)。
	manualRoundHeader = "【近期一问一答】"
)

// CompactRound 轮末压缩:把本轮记录并入会话摘要,返回新的摘要文本。
// toolCalls 是本轮工具调用次数(0 = 纯问答轮次,走机械追加)。
// 返回空串 = 本轮不压缩(开关关闭、记录为空、模型不可用、生成失败、超出预算)。
func (a *App) CompactRound(convId, prevSummary, roundDigest string, toolCalls int) string {
	cfg := a.loadSettings()
	if !cfg.RoundCompact {
		return ""
	}
	prev := strings.TrimSpace(prevSummary)
	round := strings.TrimSpace(roundDigest)
	if round == "" {
		return ""
	}

	// 轻量轮次:机械追加(不调模型)。拼接后超出摘要上限时放弃本轮,
	// 交给带工具调用的轮次或水位压缩去消化 —— 返回空 = 历史原样保留。
	if toolCalls <= 0 && len([]rune(round)) <= roundCompactManualChars {
		next := appendManualRound(prev, round)
		ctxlog.Emit(convId, "round_compact", map[string]any{
			"mode": "manual", "ok": next != "", "toolCalls": toolCalls,
			"prevChars": len([]rune(prev)), "roundChars": len([]rune(round)), "nextChars": len([]rune(next)),
		})
		return next
	}

	model := resolveCompactionModel(cfg, strings.TrimSpace(cfg.DefaultModel))
	apiKey := strings.TrimSpace(cfg.APIKey)
	baseURL := strings.TrimRight(cfg.APIServer, "/")
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}
	if model == "" || apiKey == "" {
		ctxlog.Emit(convId, "round_compact", map[string]any{
			"mode": "model", "ok": false, "reason": "未配置可用的摘要模型或密钥", "toolCalls": toolCalls,
		})
		return ""
	}

	// 输入按「头 + 尾」保留:结论与待办通常在末尾,只截头部会把它们丢掉。
	digest, kept := summaryInputDigest(round)
	prompt := promptText("round_summary", map[string]any{"Previous": prev, "Round": digest})
	sctx, cancel := context.WithTimeout(context.Background(), roundCompactTimeout)
	defer cancel()
	reply, err := callLLMWithParams(sctx, sharedLLMClient120(), baseURL, apiKey, model, prompt, nil,
		map[string]any{"max_tokens": roundCompactMaxTokens})
	if err != nil || strings.TrimSpace(reply) == "" {
		reason := "上游返回空"
		if err != nil {
			reason = err.Error()
		}
		ctxlog.Emit(convId, "round_compact", map[string]any{
			"mode": "model", "ok": false, "reason": reason, "toolCalls": toolCalls, "model": model,
		})
		return ""
	}
	next := strings.TrimSpace(reply)
	ctxlog.Emit(convId, "round_compact", map[string]any{
		"mode": "model", "ok": true, "toolCalls": toolCalls, "model": model,
		"prevChars": len([]rune(prev)), "roundChars": len([]rune(round)), "keptChars": kept, "nextChars": len([]rune(next)),
	})
	return next
}

// appendManualRound 把一轮轻量记录追加到摘要尾部(不改动旧摘要的任何字节)。
// 拼接后超过摘要长度上限时返回空串:机械追加没有「重写压缩」的能力,
// 硬塞进去只会让摘要无限膨胀,交给后续的模型合并处理。
func appendManualRound(prev, round string) string {
	line := oneLine(round, roundCompactManualLine)
	if line == "" {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(prev)
	if prev == "" {
		sb.WriteString(manualRoundHeader)
	} else if !strings.Contains(prev, manualRoundHeader) {
		sb.WriteString("\n\n")
		sb.WriteString(manualRoundHeader)
	} else {
		sb.WriteString("\n")
	}
	sb.WriteString("\n- ")
	sb.WriteString(line)
	next := strings.TrimSpace(sb.String())
	if len([]rune(next)) > summaryRollupChars {
		return ""
	}
	return next
}

// oneLine 把多行记录压成一行(摘要里的条目必须一行一条),超长按尾部截断:
// 结论在末尾,截尾比截头更有信息量。
func oneLine(s string, limit int) string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	line := strings.TrimSpace(strings.Join(out, " / "))
	r := []rune(line)
	if len(r) <= limit {
		return line
	}
	return "…" + string(r[len(r)-limit:])
}
