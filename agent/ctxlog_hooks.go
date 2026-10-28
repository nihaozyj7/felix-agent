package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"time"

	"felix/ctxlog"
)

/* ---------------- 上下文埋点(引擎侧) ----------------
 *
 * 目的:用户实际跑一段时间后,能凭日志回答这几个问题——
 *   - 每轮上下文实际占用多少、离阈值多远、估算与真实 usage 差多少;
 *   - 压缩是「阈值触发」还是「超窗自救」触发的、压掉了多少、花了多久;
 *   - 工具结果回填占了多少上下文(动态预览是否真的省下来了);
 *   - 一个请求里轮数/总量/cache 命中率(压缩是否把缓存前缀打穿)。
 *
 * 只记数值与计数,不记对话正文。埋点全部走 ctxlog.Emit(异步、永不阻塞),
 * 关闭埋点时为空操作。
 */

// CompactReasonKey 压缩触发原因的 ctx 键:引擎在调用 Host.Compact 前写入
// "threshold"(阈值触发)或 "overflow"(超窗自救),宿主据此埋点区分。
type compactReasonKeyType struct{}

var CompactReasonKey = compactReasonKeyType{}

// WithCompactReason 给 ctx 标注本次压缩的触发原因(空串表示未知)。
func WithCompactReason(ctx context.Context, reason string) context.Context {
	return context.WithValue(ctx, CompactReasonKey, reason)
}

// CompactReason 读取压缩触发原因。
func CompactReason(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	s, _ := ctx.Value(CompactReasonKey).(string)
	return s
}

// compactThresholdKeyType 压缩阈值线(消息 token 数)的 ctx 键。
type compactThresholdKeyType struct{}

var compactThresholdKey = compactThresholdKeyType{}

// WithCompactThreshold 给 ctx 标注本次压缩的「阈值线」(消息估算 token 数,
// 即 msgBudget × 压缩阈值%):宿主据此判断免费裁剪是否已经够用,够用就不再
// 重写摘要(避免为了少量收益把 system 之后的缓存前缀全部打穿)。
func WithCompactThreshold(ctx context.Context, tokens int) context.Context {
	return context.WithValue(ctx, compactThresholdKey, tokens)
}

// CompactThreshold 读取压缩阈值线;未设置返回 0。
func CompactThreshold(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	if v, ok := ctx.Value(compactThresholdKey).(int); ok {
		return v
	}
	return 0
}

// ctxLogRequest 记录一次请求的上下文预算(请求开始时一次)。
// sysHash 为 system prompt 的指纹:同一次请求前后 sysHash 变化 = 前缀被打断,
// 可直接解释 cache 全量 miss 的来源(否则只能靠 fixed 数值反推)。
func ctxLogRequest(req StreamRequest, model string, ctxLimit, fixedTokens, reservedOutput, msgBudget int, threshold float64, sysHash string) {
	ctxlog.Emit(req.ConvId, "request", map[string]any{
		"reqId":       req.RequestId,
		"model":       model,
		"ctxLimit":    ctxLimit,
		"fixed":       fixedTokens,
		"reserved":    reservedOutput,
		"msgBudget":   msgBudget,
		"threshold":   threshold,
		"maxOutput":   req.MaxOutputTokens,
		"history":     len(req.History),
		"compacted":   req.CompactedCount,
		"sumChars":    len([]rune(req.CompactedSummary)),
		"promptChars": len([]rune(req.Prompt)),
		"bias":        TokenEstimateBias(),
		"sysHash":     sysHash,
	})
}

// ctxLogRound 记录每轮模型调用前的上下文状态(压缩判定用的同一口径)。
// estTrigger 为真实口径的阈值线(消息维度,前端刻度按它显示);
// estTriggerEst 为按估算偏差折算后的判定阈值线(引擎真正比较的值)。
func ctxLogRound(req StreamRequest, round, msgs, estMsgs, estTotal, msgBudget int, toolCount, estTrigger, estTriggerEst int) {
	ctxlog.Emit(req.ConvId, "round", map[string]any{
		"reqId":      req.RequestId,
		"round":      round,
		"msgs":       msgs,
		"estMsgs":    estMsgs,
		"estTotal":   estTotal,
		"msgBudget":  msgBudget,
		"tools":      toolCount,
		"pressure":   ContextPressure(),
		"estTrigger": estTrigger,
		"estTrigEst": estTriggerEst,
	})
}

// ctxLogLLM 记录一次真实模型调用的用量与估算偏差。
func ctxLogLLM(req StreamRequest, round, estSent int, u Usage, finish string, toolCalls int, elapsedMs int64) {
	ratio := 0.0
	if estSent > 0 {
		ratio = float64(u.PromptTokens) / float64(estSent)
	}
	hitRate := 0.0
	if total := u.CacheHitTokens + u.CacheMissTokens; total > 0 {
		hitRate = float64(u.CacheHitTokens) / float64(total)
	}
	ctxlog.Emit(req.ConvId, "llm", map[string]any{
		"reqId":      req.RequestId,
		"round":      round,
		"estSent":    estSent,
		"promptTok":  u.PromptTokens,
		"ratio":      ratio,
		"cacheHit":   u.CacheHitTokens,
		"cacheMiss":  u.CacheMissTokens,
		"cacheRate":  hitRate,
		"completion": u.CompletionTokens,
		"reasoning":  u.ReasoningTokens,
		"finish":     finish,
		"toolCalls":  toolCalls,
		"ms":         elapsedMs,
	})
}

// ctxLogRequestEnd 记录一次请求的整体结果(轮数、累计用量、残留上下文)。
func ctxLogRequestEnd(req StreamRequest, rounds int, u Usage, msgs []map[string]any, errMsg string, elapsedMs int64) {
	estMsgs := EstimateMessagesTokens(msgs)
	hitRate := 0.0
	if total := u.CacheHitTokens + u.CacheMissTokens; total > 0 {
		hitRate = float64(u.CacheHitTokens) / float64(total)
	}
	ctxlog.Emit(req.ConvId, "request_end", map[string]any{
		"reqId":      req.RequestId,
		"rounds":     rounds,
		"msgs":       len(msgs),
		"estMsgs":    estMsgs,
		"promptTok":  u.PromptTokens,
		"completion": u.CompletionTokens,
		"reasoning":  u.ReasoningTokens,
		"cacheRate":  hitRate,
		"err":        errMsg,
		"ms":         elapsedMs,
	})
}

// ctxLogOverflow 记录一次上下文超窗(模型报错)事件。
func ctxLogOverflow(req StreamRequest, round int, recovered bool) {
	ctxlog.Emit(req.ConvId, "overflow", map[string]any{
		"reqId":     req.RequestId,
		"round":     round,
		"recovered": recovered,
	})
}

// ctxLogNow 返回当前毫秒时间戳(埋点计时用)。
func ctxLogNow() int64 { return time.Now().UnixMilli() }

/* ---------------- 工具调用与耗时分段埋点 ----------------
 *
 * 回答两类问题:
 *   1. 时间花在哪——模型调用(llm.ms)、工具执行(tool_call.execMs)、
 *      等用户确认(tool_call.askMs)、压缩(compact.ms);
 *   2. 上下文质量——同一工具用同样参数被重复调用多少次(tool_call.dup),
 *      这既是「循环/误用」的信号,也是「旧结果被压掉后重跑命令」的证据。
 *
 * argHash 只对「工具名 + 参数原文」做 fnv64a 取 16 位十六进制,不可逆、
 * 不含正文,但能跨轮次/跨请求精确识别「同一个调用」。
 */

// argFingerprint 计算「工具名 + 参数」的短指纹(16 位十六进制)。
func argFingerprint(tool string, args json.RawMessage) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(tool))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(args)
	return fmt.Sprintf("%016x", h.Sum64())
}

// textFingerprint 计算一段文本的稳定短指纹(16 位十六进制),不含原文。
// 用于 system prompt:前缀哈希一变,该请求之后的历史在 prompt cache 里必然全 miss,
// 埋点里有它就无需再靠 fixed 数值反推「是我们改了前缀还是上游没命中」。
func textFingerprint(s string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("%016x", h.Sum64())
}

// ctxLogRoundEnd 记录一轮的耗时分段:模型调用 vs 工具执行 vs 等用户确认。
// 用户体感「一轮对话跑很久」时,靠它判断时间花在模型、工具(如 run_command 长命令)
// 还是权限确认等待上;estMsgs/msgs 同时给出该轮结束时的上下文体积。
func ctxLogRoundEnd(req StreamRequest, round int, llmMs, toolMs, askMs int64, totalMs int64, tools int, msgs, estMsgs int) {
	ctxlog.Emit(req.ConvId, "round_end", map[string]any{
		"reqId":   req.RequestId,
		"round":   round,
		"llmMs":   llmMs,
		"toolMs":  toolMs,
		"askMs":   askMs,
		"totalMs": totalMs,
		"tools":   tools,
		"msgs":    msgs,
		"estMsgs": estMsgs,
	})
}

// ctxLogToolCall 记录一次工具调用的参数指纹、重复次数与耗时分段。
// dup = 本请求内此前出现过的相同指纹次数(0 = 首次)。
// askMs 为「权限判定 + 等待用户确认」耗时,execMs 为工具自身执行耗时。
func ctxLogToolCall(convId, reqId string, round int, tool, argHash string, dup int, askMs, execMs int64, isErr bool) {
	ctxlog.Emit(convId, "tool_call", map[string]any{
		"reqId":   reqId,
		"round":   round,
		"tool":    tool,
		"argHash": argHash,
		"dup":     dup,
		"askMs":   askMs,
		"execMs":  execMs,
		"isErr":   isErr,
	})
}
