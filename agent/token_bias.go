package agent

import "sync"

/* ---------------- token 估算在线校准 ----------------
 *
 * estimateTextTokens 是字符加权估算(CJK 1 字≈1 token、ASCII 4 字符≈1 token),
 * 对代码/JSON/表格类内容系统性偏低,且不计每条消息的 role/包装开销与工具 schema
 * 的结构开销。实测偏差可达 20% 以上:估算「到阈值 70%」时真实占用可能已接近 90%,
 * 压缩时机被整体推后,极端情况下直接撞上下文上限。
 *
 * 这里用 API 返回的真实 usage.prompt_tokens 做在线校准:
 *
 *	bias = 真实 / 估算,取指数移动平均(EMA)平滑,限幅 [_biasMin, _biasMax]
 *
 * bias > 1 表示估算偏低 → 预算按比例缩小,阈值判定随之提前。校准是进程级共享的
 * (估算器本身的偏差与对话无关),首次请求前 bias = 1(不改变原有行为)。
 */

const (
	// TokenBiasAlpha EMA 平滑系数(新样本权重)。取 0.3:单次异常请求不会把系数带偏,
	// 连续几次同向偏差能在 3~5 轮内收敛。
	TokenBiasAlpha = 0.3
	_biasMin       = 0.5
	_biasMax       = 3.0
)

var (
	tokenBiasMu    sync.RWMutex
	tokenBiasValue float64 // 0 = 尚无样本,视为未校准
)

// TokenEstimateBias 返回当前估算偏置系数(>1 表示估算偏低,需压缩预算)。
// 未校准时返回 1(保持原行为)。
func TokenEstimateBias() float64 {
	tokenBiasMu.RLock()
	defer tokenBiasMu.RUnlock()
	if tokenBiasValue <= 0 {
		return 1
	}
	return tokenBiasValue
}

// CalibrateTokenEstimate 用一次真实请求校准估算器:
// estTotal 为发出该请求前对「system + 工具 schema + 消息」的总估算,
// realPromptTokens 为该请求返回的 usage.prompt_tokens。
// 任一参数非正、或比值落在限幅之外(多半是带图/带缓存的异常样本)时忽略本次样本。
func CalibrateTokenEstimate(estTotal, realPromptTokens int) {
	if estTotal <= 0 || realPromptTokens <= 0 {
		return
	}
	ratio := float64(realPromptTokens) / float64(estTotal)
	if ratio < _biasMin || ratio > _biasMax {
		return
	}
	tokenBiasMu.Lock()
	defer tokenBiasMu.Unlock()
	if tokenBiasValue <= 0 {
		tokenBiasValue = ratio // 首个样本直接采用
		return
	}
	tokenBiasValue = tokenBiasValue*(1-TokenBiasAlpha) + ratio*TokenBiasAlpha
	if tokenBiasValue < _biasMin {
		tokenBiasValue = _biasMin
	}
	if tokenBiasValue > _biasMax {
		tokenBiasValue = _biasMax
	}
}

// ResetTokenEstimateBias 清空校准状态(测试用,使各用例互不影响)。
func ResetTokenEstimateBias() {
	tokenBiasMu.Lock()
	defer tokenBiasMu.Unlock()
	tokenBiasValue = 0
}

// RealInputTokens 估算「本轮实际会发送的输入规模」的真实口径 token 数。
//
// 口径选择的理由:估算器对代码/JSON/工具结果系统性偏低(实测 ratio p50 1.77),
// 拿估算值去和用户设置的百分比阈值比较,阈值会被整体推后甚至永远等不到。
// 因此以**上一轮真实 usage.prompt_tokens** 为基准,叠加「上一轮之后新增的消息」
// 的估算(工具结果、新用户消息只存在于本地,没有实测值可用)。
//
// lastPromptMsgCount 是那次请求实际发送的消息条数;首轮(无实测)退回
// 「估算 × TokenEstimateBias()」。带图请求的 prompt_tokens 含固定图片估值,
// 偏差较大,由调用方决定是否沿用该样本(见 hasVisionContent)。
func RealInputTokens(lastPromptTokens, lastPromptMsgCount int, messages []map[string]any, fixedTokens int) int {
	if lastPromptTokens > 0 {
		real := lastPromptTokens
		if lastPromptMsgCount >= 0 && lastPromptMsgCount < len(messages) {
			real += EstimateMessagesTokens(messages[lastPromptMsgCount:])
		}
		return real
	}
	est := EstimateMessagesTokens(messages)
	if fixedTokens > 0 {
		est += fixedTokens
	}
	return int(float64(est) * TokenEstimateBias())
}

// hasVisionContent 判断消息序列里是否含 vision 数组型 content(带图/带视频的请求)。
// 图片与视频都按固定估值计 token,与真实计费差异大,这类请求的样本不用于校准估算器。
func hasVisionContent(messages []map[string]any) bool {
	for _, m := range messages {
		if _, ok := m["content"].([]map[string]any); ok {
			return true
		}
	}
	return false
}
