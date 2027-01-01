package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"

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

// compactRoundKeyType 压缩发生时所在工具轮次的 ctx 键。
type compactRoundKeyType struct{}

var compactRoundKey = compactRoundKeyType{}

// WithCompactRound 给 ctx 标注本次压缩发生在第几轮:宿主据此把压缩过程卡片
// 放进气泡里对应轮次的过程区,而不是全都堆到第一轮(顺序会看起来像发生了第二次)。
func WithCompactRound(ctx context.Context, round int) context.Context {
	return context.WithValue(ctx, compactRoundKey, round)
}

// CompactRound 读取压缩发生的轮次;未设置返回 0。
func CompactRound(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	if v, ok := ctx.Value(compactRoundKey).(int); ok {
		return v
	}
	return 0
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
		"bias":        1.0, // 每次 Run 独立冷启动
		"sysHash":     sysHash,
	})
}

// ctxLogRound 记录每轮模型调用前的上下文状态(压缩判定用的同一口径)。
// estTrigger 为真实口径的阈值线(消息维度,前端刻度按它显示);
// estTriggerEst 为按估算偏差折算后的判定阈值线;
// realTok 为本轮输入规模的真实口径(上一轮 usage.prompt_tokens + 新增消息估算),
// 微压缩水位线按它判定,与 llm 事件的 promptTok 对照可验证口径是否可信。
// pressure 为本轮上下文压力(由引擎当轮算好传入,不读包级全局量)。
func ctxLogRound(req StreamRequest, round, msgs, estMsgs, estTotal, msgBudget int, toolCount, estTrigger, estTriggerEst, realTok int, pressure float64) {
	ctxlog.Emit(req.ConvId, "round", map[string]any{
		"reqId":      req.RequestId,
		"round":      round,
		"msgs":       msgs,
		"estMsgs":    estMsgs,
		"estTotal":   estTotal,
		"msgBudget":  msgBudget,
		"tools":      toolCount,
		"pressure":   pressure,
		"estTrigger": estTrigger,
		"estTrigEst": estTriggerEst,
		"realTok":    realTok,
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

// reqFailure 描述一次请求失败的原因(成功或用户主动停止时 Kind 为空或 "canceled")。
//
// 为什么要拆成这么多字段:只记一个 "model_error" 时,事后无法区分
// 「网关 3 分钟没吐一个字节」「上游返回 HTTP 500」「流半路断开」,只能靠
// request_end 的 ms 反推;把归类、原文、失败轮次/尝试次数都落盘,才能直接定位。
type reqFailure struct {
	Kind    string // 错误归类,见 classifyLLMError
	Detail  string // 原始错误文本(截断后)
	Round   int    // 失败发生的轮次(与成功轮次的 rounds 对照即可知道在第几轮崩的)
	Attempt int    // 失败发生在该轮的第几次尝试(-1 表示未进入模型调用)
}

// summary 拼成一行可读摘要,写进 request_end 的 err 字段(老工具/肉眼都用它)。
func (f reqFailure) summary() string {
	if f.Kind == "" {
		return ""
	}
	if f.Detail == "" {
		return f.Kind
	}
	return f.Kind + ": " + truncateLog(f.Detail, 300)
}

// truncateLog 截断日志文本(按 rune 截,避免切断 UTF-8)。
func truncateLog(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ctxLogRequestEnd 记录一次请求的整体结果(轮数、累计用量、残留上下文、失败原因)。
func ctxLogRequestEnd(req StreamRequest, rounds int, u Usage, msgs []map[string]any, fail reqFailure, elapsedMs int64) {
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
		"err":        fail.summary(),
		"errKind":    fail.Kind,
		"errDetail":  truncateLog(fail.Detail, 600),
		"errRound":   fail.Round,
		"errAttempt": fail.Attempt,
		"ms":         elapsedMs,
	})
}

// ctxLogModelAttempt 记录单次模型调用尝试(成功与失败的尝试都记)。
//
// 一个请求的同一轮可能重试多次(modelRetryMax),而 request_end 只保留最终
// 错误原文;有这条埋点才能回答「每次尝试各耗多久、有没有收到响应头、
// 吐了多少字才断」——「180s 空闲超时」与「秒失败」的排查方向完全不同。
// firstMs 是「请求发出 → 首个增量」的耗时,负数表示整次尝试没有任何增量。
func ctxLogModelAttempt(req StreamRequest, round, attempt int, ms, firstMs int64,
	thinkChars, textChars, tools int, finish, errKind, errText string, lastThinkMs int64) {
	ctxlog.Emit(req.ConvId, "model_attempt", map[string]any{
		"reqId":       req.RequestId,
		"round":       round,
		"attempt":     attempt,
		"ms":          ms,
		"firstMs":     firstMs,
		"lastThinkMs": lastThinkMs,
		"thinkChars":  thinkChars,
		"textChars":   textChars,
		"tools":       tools,
		"finish":      finish,
		"errKind":     errKind,
		"err":         truncateLog(errText, 600),
	})
}

// errText 取错误原文(日志用;err 为 nil 返回空串)。
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// classifyLLMError 把模型调用错误归类成稳定的短标签,供日志与统计使用。
//
// 不引入新的错误类型:stream.go 返回的是普通 fmt.Errorf,这里按文案归类,
// 归类规则必须与那边的错误文案保持同步(改文案要改这里)。归类只用于排查,
// 不影响重试与超窗自救的判定逻辑。
func classifyLLMError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return "canceled"
	case IsContextOverflowError(err):
		return "context_overflow"
	case strings.Contains(msg, "空闲超时"):
		return "idle_timeout"
	case strings.Contains(msg, "提前断开"):
		return "stream_broken"
	case strings.Contains(msg, "HTTP 4"):
		return "http_4xx"
	case strings.Contains(msg, "HTTP 5"):
		return "http_5xx"
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "EOF") ||
		strings.Contains(msg, "connection reset") || strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "no such host") || strings.Contains(msg, "connectex"):
		return "network"
	}
	return "other"
}

// ctxLogOverflow 记录一次上下文超窗(模型报错)事件。
func ctxLogOverflow(req StreamRequest, round int, recovered bool) {
	ctxlog.Emit(req.ConvId, "overflow", map[string]any{
		"reqId":     req.RequestId,
		"round":     round,
		"recovered": recovered,
	})
}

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
// 用户体感「一轮对话跑很久」时,靠它判断时间花在模型、工具(如命令工具长命令)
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

// ctxLogMediaTrim 记录一次「请求体过大 → 移除历史附图」的护栏动作。
// 与 prune 分开记:这里的收益是请求体字节数,不是 token。
func ctxLogMediaTrim(req StreamRequest, round, trimmed, bytesAfter int) {
	ctxlog.Emit(req.ConvId, "media_trim", map[string]any{
		"reqId":      req.RequestId,
		"round":      round,
		"trimmed":    trimmed,
		"bytesAfter": bytesAfter,
		"limit":      maxRequestPayloadBytes,
	})
}

// ctxLogPrune 记录一次旧工具结果微压缩。
// 这条埋点专为验证「清理是否值得」而设:pruned 条数与 savedRunes 是收益,
// 该轮及下一轮 llm 事件的 cacheHit 是否归零是代价(改写历史前缀会整段失配)。
func ctxLogPrune(req StreamRequest, round, realTok, threshold, pruned, savedRunes int) {
	ctxlog.Emit(req.ConvId, "prune", map[string]any{
		"reqId":      req.RequestId,
		"round":      round,
		"realTok":    realTok,
		"threshold":  threshold,
		"pruned":     pruned,
		"savedRunes": savedRunes,
	})
}
