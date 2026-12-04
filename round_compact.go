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
 * 摘要由**只读子 agent** 生成(见 summary_agent.go),不是代码拼:
 * 代码只能机械累加(把每轮记录一行行接上去),那不是摘要而是越来越长的流水账;
 * 重写需要判断力 —— 哪些资料下一轮还能复用、用户已经拍板了什么、哪些是废话。
 * 子 agent 拿到「已有摘要 + 本轮记录」与 ls/read/grep/glob,可以自己核对工作区事实,
 * 产出「可复用资料 / 用户的决策树 / 近期重要信息」三类内容的当前状态快照。
 * 所有轮次都走它(含纯问答轮次):两套规则并存时,机械追加那条路会把摘要
 * 重新拖回累加膨胀(历史教训见下)。
 *
 * 安全约束:任何失败都必须返回空串。前端只在摘要非空时写回覆盖进度,
 * 返回空等于「本轮不压缩」,下一轮照旧带历史原文 —— 宁可多花 token,
 * 也不能因为摘要生成失败把历史抹掉。
 *
 * 摘要长度:摘要是「当前状态快照」,不是流水账,必须收敛。
 *   - 目标预算 roundCompactSummaryChars:提示词按它要求模型重写;
 *   - 模型没照预算写(超预算)→ shrinkRoundSummary 再压一次;
 *   - 二次压缩后仍超硬上限 roundCompactSummaryHardChars → 返回空,不写回。
 * 历史教训:早期提示词要求「旧摘要条目原样保留」且代码没有长度闸门,
 * 摘要随轮次单调累加(同一对象的多轮改动、过程旁白全留在里面),实测单条到过 2162 字。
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
	// roundCompactSummaryChars 摘要的**目标字数上限**。摘要是「当前状态快照」,
	// 不是流水账:要装得下可复用资料与用户的决策树,又要收敛,
	// 超出后必须再压一次(见 shrinkRoundSummary)。
	roundCompactSummaryChars = 2500
	// roundCompactSummaryHardChars 摘要的**硬上限**:二次压缩后仍然超过它,
	// 本轮放弃(返回空 = 不写回,历史原文照旧进下一轮)。宁可多花 token,
	// 也不能把一份膨胀的摘要写回去当成后续所有轮次的上下文。
	roundCompactSummaryHardChars = 4000
	// roundCompactMaxTokens 摘要输出上限(摘要目标字数约合 2500 token 上下,留余量)。
	roundCompactMaxTokens = 4000
	// roundCompactTimeout 单轮摘要的总超时:子 agent 可能要跑几轮工具调用,
	// 但上游卡住不能把这条异步链路挂死。
	roundCompactTimeout = 180 * time.Second
)

// CompactRound 轮末压缩:把本轮记录并入会话摘要,返回新的摘要文本。
// 返回空串 = 本轮不压缩(开关关闭、记录为空、模型不可用、生成失败、超出预算)。
func (a *App) CompactRound(convId, prevSummary, roundDigest string) string {
	cfg := a.loadSettings()
	if !cfg.RoundCompact {
		return ""
	}
	prev := strings.TrimSpace(prevSummary)
	round := strings.TrimSpace(roundDigest)
	if round == "" {
		return ""
	}

	model := resolveCompactionModel(cfg, strings.TrimSpace(cfg.DefaultModel))
	apiKey := strings.TrimSpace(cfg.APIKey)
	baseURL := strings.TrimRight(cfg.APIServer, "/")
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}
	if model == "" || apiKey == "" {
		ctxlog.Emit(convId, "round_compact", map[string]any{
			"mode": "agent", "ok": false, "reason": "未配置可用的摘要模型或密钥",
		})
		return ""
	}

	// 工作区:子 agent 靠它核对事实。取不到也继续 —— 工具会自己报错,
	// 模型仍能凭「已有摘要 + 本轮记录」写出摘要。
	ws, werr := workspaceFor(convId)
	if werr != nil {
		ctxlog.Emit(convId, "round_compact", map[string]any{
			"mode": "agent", "ok": true, "warn": "取工作区失败,摘要无法核对文件: " + werr.Error(),
		})
		ws = ""
	}

	// 输入按「头 + 尾」保留:结论与待办通常在末尾,只截头部会把它们丢掉。
	digest, kept := summaryInputDigest(round)
	/* 挂应用生命周期 ctx:这条链路是异步的、没有用户可感知的等待方,应用退出时
	 * 必须跟着取消,不能把进程留住(子 agent 最长要跑 8 轮工具调用)。 */
	parent := a.lifecycleCtx()
	sctx, cancel := context.WithTimeout(parent, roundCompactTimeout)
	defer cancel()
	next, toolRounds, err := a.runSummaryAgent(sctx, convId, ws, baseURL, apiKey, model, prev, digest)
	if err != nil || strings.TrimSpace(next) == "" {
		reason := "上游返回空"
		if err != nil {
			reason = err.Error()
		}
		ctxlog.Emit(convId, "round_compact", map[string]any{
			"mode": "agent", "ok": false, "reason": reason, "model": model, "toolRounds": toolRounds,
		})
		return ""
	}
	next = strings.TrimSpace(next)
	// 超出目标预算 → 再压一次:模型没照预算写是常态(它只看到「字数上限」这条要求),
	// 必须在代码侧兜住,否则摘要还是会一轮比一轮长。
	shrunk := false
	if len([]rune(next)) > roundCompactSummaryChars {
		if tight := a.shrinkRoundSummary(parent, baseURL, apiKey, model, next); tight != "" && len([]rune(tight)) < len([]rune(next)) {
			next, shrunk = tight, true
		}
	}
	if len([]rune(next)) > roundCompactSummaryHardChars {
		ctxlog.Emit(convId, "round_compact", map[string]any{
			"mode": "agent", "ok": false, "reason": "摘要超出硬上限",
			"model": model, "nextChars": len([]rune(next)), "hardMax": roundCompactSummaryHardChars,
		})
		return ""
	}
	ctxlog.Emit(convId, "round_compact", map[string]any{
		"mode": "agent", "ok": true, "model": model, "toolRounds": toolRounds,
		"prevChars": len([]rune(prev)), "roundChars": len([]rune(round)), "keptChars": kept,
		"nextChars": len([]rune(next)), "shrunk": shrunk,
	})
	return next
}

// shrinkRoundSummary 把超预算的摘要压回预算内(一次模型调用)。失败返回空串,
// 调用方据此保留未压缩的那版(信息不丢,只是偏长,下一轮还会再试)。
// 走 callLLMWithTools(而不是 callLLMWithParams)是为了复用它的 finish_reason 检查:
// 被 max_tokens 截断的「压缩后摘要」是半截的,必须当失败处理。
func (a *App) shrinkRoundSummary(ctx context.Context, baseURL, apiKey, model, summary string) string {
	prompt := promptText("summary_shrink", map[string]any{
		"Summary": summary, "Max": roundCompactSummaryChars,
	})
	sctx, cancel := context.WithTimeout(ctx, roundCompactTimeout)
	defer cancel()
	reply, _, err := callLLMWithTools(sctx, sharedLLMClient120(), baseURL, apiKey, model,
		[]map[string]any{{"role": "user", "content": prompt}}, nil, roundCompactMaxTokens, true)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(reply)
}
