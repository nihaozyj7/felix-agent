package agent

import (
	"context"
	"fmt"
)

/* ---------------- 压缩状态与每轮压缩阶段 ---------------- */

// compactState 保存跨轮存活的上下文压缩状态:微压缩的轮次边界、真实输入水位校准
// 基准、待降级的工具附图下标。主循环不再直接改这些下标,相关维护统一走这里的方法。
type compactState struct {
	// roundMsgStart 逐轮记录「本轮开始时 messages 的长度」:旧工具结果微压缩靠它划出
	// 「最近 K 轮」的边界(见 microcompact.go)。历史消息全在 roundMsgStart[0] 之前,
	// 不会被当成可清理对象。
	roundMsgStart []int
	// lastPromptTokens / lastPromptMsgCount:上一轮的真实输入量与「该次请求实际发送
	// 的消息条数」—— 上下文压力的口径要从「估算器折算」换成真实 prompt_tokens。
	// 实测估算只有真实的 57% 左右(ratio p50 1.77,见 token_bias.go),按估算判水位会
	// 让阈值永远等不到。上一轮之后新增的消息(工具结果/新用户消息)只能估算,
	// 叠加在真实值上。
	lastPromptTokens   int
	lastPromptMsgCount int
	// pendingVisionIdx / pendingImages:待降级的工具附图消息,模型调用成功后把这条
	// 消息原地降级为一行占位,图片的 base64 只活一轮。这两个状态必须跨轮存活 ——
	// 降级发生在「下一轮调用成功之后」,若在每轮开头重置,pendingVisionIdx 永远是 -1,
	// 降级代码从不执行,附图就一直堆在 messages 里:token 估算按固定值计看不见这层
	// 体积,请求体却随轮数线性膨胀(实测长循环累积几十张 2MB 截图,把网关的请求体
	// 上限撑爆,表现为「跑了几十轮后必然中断」)。
	pendingVisionIdx int
	pendingImages    []VisionImage
}

func newCompactState() *compactState {
	return &compactState{pendingVisionIdx: -1}
}

// beginRound 登记本轮开始时 messages 的长度(微压缩的轮次边界)。
func (s *compactState) beginRound(messages []map[string]any) {
	s.roundMsgStart = append(s.roundMsgStart, len(messages))
}

// resetAfterCompact 压缩重建 messages 之后,修复所有「按旧序列下标寻址」的跨轮状态(R18)。
// 细则见 resetIndexesAfterCompact。
func (s *compactState) resetAfterCompact(messages []map[string]any) {
	resetIndexesAfterCompact(messages, &s.roundMsgStart, &s.lastPromptTokens, &s.lastPromptMsgCount, &s.pendingVisionIdx, &s.pendingImages)
}

// resetWatermark 清掉真实输入水位的校准基准(切换模型或窗口后旧基准不再适用)。
func (s *compactState) resetWatermark() {
	s.lastPromptTokens, s.lastPromptMsgCount = 0, 0
}

// degradePendingVision 把待降级的工具附图消息原地降级为一行占位,并清掉失效的水位基准。
func (s *compactState) degradePendingVision(messages []map[string]any) {
	if s.pendingVisionIdx < 0 || s.pendingVisionIdx >= len(messages) {
		return
	}
	messages[s.pendingVisionIdx] = visionImagePlaceholder()
	s.resetWatermark()
	s.pendingVisionIdx = -1
	s.pendingImages = nil
}

// attachImages 把本轮工具附带的图片合并成一条 user vision 消息,紧跟在 tool 消息之后
// (Chat Completions 的 tool 消息不能带图,只能降级到随后的 user 消息;
// 视觉信息对模型而言完整,只是位置落在 user content 数组上)。
func (s *compactState) attachImages(messages []map[string]any, images []VisionImage) []map[string]any {
	// 上一条附图若还没降级(它那轮调用一直失败重试中),先降掉再追加:
	// 否则新消息会顶掉待降级下标,旧图就永久留在上下文里了。
	s.degradePendingVision(messages)
	messages = append(messages, mediaAttachMessage(images))
	s.pendingVisionIdx = len(messages) - 1
	s.pendingImages = images
	return messages
}

// recordPrompt 记录本轮真实输入量与「本次请求实际发送的消息条数」,作为下一轮真实
// 口径的基准(见 RealInputTokens);随后把上一轮的附图消息降级 —— 图片只存活一轮,
// 本次调用成功后立刻原地降为占位(路径仍留在 tool_calls 的调用参数里,模型需要再看
// 时照原参数重调 view_image)。调用失败重试期间保留图片(重试那一轮仍然需要它)。
// 带图轮次的水位照常记录:图片按固定估值计入 prompt_tokens,附图被占位时再清掉基准。
func (s *compactState) recordPrompt(messages []map[string]any, promptTokens int) {
	s.lastPromptTokens = promptTokens
	s.lastPromptMsgCount = len(messages)
	s.degradePendingVision(messages)
}

// roundCompactPhase 一轮调用模型前的上下文压缩阶段:摘要压缩与摘要后仍超发送预算
// 时的兜底清理。只改 messages 与本轮的估算值,不动主循环的其他状态。
type roundCompactPhase struct {
	host            Host
	req             StreamRequest
	round           int
	baseURL, apiKey string

	state    *compactState
	messages *[]map[string]any

	fixedTokens    int
	msgBudget      int
	estThreshold   int
	pruneThreshold int
	realInput      int
}

// prepare 按估算值判定是否触发压缩:超过阈值才触发摘要压缩(低频);
// 之后摘要可能仍不足以回到预算内,只额外清理当前批次之前的旧结果,保留刚得到的
// 工具证据;估算仍偏高时由服务端判定,不循环生成摘要。返回(可能已变小的)estMsgs。
//
// 阈值口径:当前实际输入(固定开销 + 消息估算)占「完整上下文窗口」的比例,不以扣掉
// 输出预留/安全余量/估算偏差后的消息预算为分母——那样 1M 窗口里只用掉三成就会触发
// 压缩,用户设的 70% 形同虚设。判定要先把阈值线折算成「估算口径」:估算器对
// 代码/JSON/工具结果系统性偏低(实测 ratio p50 1.47、p90 2.01,见 token_bias.go),
// 直接比较会让阈值永远等不到——估算 266k(70%)时真实输入已经 390k~560k,早已越过
// 380k 窗口。展示/埋点仍用真实口径的 thresholdTokens,前端刻度落在用户设置的百分比上。
// 安全兜底:prompt 仍不能超过可发送预算 msgBudget(窗口 - 输出预留 - 余量),
// 超过即强制压缩一次,避免上游返回 context length 错误。
func (p *roundCompactPhase) prepare(ctx context.Context, estMsgs int) int {
	messages := *p.messages
	estInput := estMsgs + p.fixedTokens
	overThreshold := estInput > p.estThreshold
	overBudget := estMsgs > p.msgBudget
	if overThreshold || overBudget {
		// 触发原因:阈值触发(用户设定)与兜底触发(可发送预算触顶)要分开记,
		// 否则日志里都写 "threshold",看不出兜底线抢在阈值之前生效。
		// 压缩目标(消息维度 token)= 阈值线扣掉固定开销,且不超过可发送预算
		compactTarget := p.estThreshold - p.fixedTokens
		if compactTarget > p.msgBudget {
			compactTarget = p.msgBudget
		}
		if compactTarget < 0 {
			compactTarget = 0
		}
		// 压缩上下文挂在 actx 上:它带着本轮模型(ModelKey),摘要模型未配置时
		// 宿主可退回当前对话模型,而不是退化成「直接丢弃旧历史」。
		ctxThreshold := WithCompactThreshold(WithCompactReason(WithCompactRound(ctx, p.round), compactReason(overThreshold, overBudget)), compactTarget)
		if removed, covered, summary := p.host.Compact(ctxThreshold, p.req.ConvId, p.baseURL, p.apiKey, p.messages, compactTarget); removed > 0 {
			// 压缩会删旧消息重建 messages,此前记下的按下标寻址的状态随之失效
			// (微压缩轮次边界、真实水位校准基准、待降级附图下标),统一重置(R18)。
			p.state.resetAfterCompact(*p.messages)
			messages = *p.messages
			// 消息列表已被改写,上面的估算作废,按压缩后的规模重算
			estMsgs = EstimateMessagesTokens(messages)
			note := ",旧对话已摘要化"
			if summary == "" {
				note = "(摘要生成失败,旧消息已直接丢弃;可检查「标题生成模型」或当前模型是否可用)"
				if covered == 0 {
					note = "(仅清理旧工具结果,完整输出可按路径 read 取回)"
				}
			}
			p.host.Emit(StreamEvent{Kind: "context_compacted", ConvId: p.req.ConvId, RequestId: p.req.RequestId,
				Content:      fmt.Sprintf("上下文已压缩:清理 %d 条旧消息%s", removed, note),
				Summary:      summary,
				CoveredCount: covered,
				Silent:       true})
		}
	}
	if estMsgs > p.msgBudget {
		end := len(messages)
		for end > 0 && (messages[end-1]["role"] == "tool" || messages[end-1]["role"] == "user") {
			end--
		}
		if n, saved := pruneOldToolResults(messages, end, 1); n > 0 {
			ctxLogPrune(p.req, p.round, p.realInput, p.pruneThreshold, n, saved)
			estMsgs = EstimateMessagesTokens(messages)
			p.host.Emit(StreamEvent{Kind: "context_compacted", ConvId: p.req.ConvId, RequestId: p.req.RequestId,
				Content: fmt.Sprintf("仍超发送预算，已进一步清理 %d 条旧工具结果", n), Silent: true})
		}
	}
	return estMsgs
}

// trimOversizedPayload 请求体体积护栏:附图以 base64 data URI 内联在消息里,token
// 估算按固定值计完全看不见这层体积(一张 1.5MB 截图 ≈ 2MB 请求体),只有真实序列化
// 才知道。即便「媒体只活一轮」已生效,单轮内并行调用多个截图/读图工具也可能一次塞进
// 十几张图。越过上限就把最老的媒体消息降级为占位(保留最近一条),否则会被上游/网关
// 的请求体上限拒绝(网关 32MB 处截断后还会报成 "missing model field",极难定位)。
// 返回更新后的 estMsgs 与 estForCall(本次实际发送量的估算)。
func trimOversizedPayload(host Host, req StreamRequest, round int, messages []map[string]any, estMsgs, fixedTokens int) (int, int) {
	estForCall := estMsgs + fixedTokens
	if !hasVisionContent(messages) {
		return estMsgs, estForCall
	}
	before := PayloadBytes(messages)
	if before <= maxRequestPayloadBytes {
		return estMsgs, estForCall
	}
	trimmed := 0
	for before > maxRequestPayloadBytes && degradeOldestVisionMessage(messages, 1) {
		trimmed++
		before = PayloadBytes(messages)
	}
	if trimmed > 0 {
		estMsgs = EstimateMessagesTokens(messages)
		estForCall = estMsgs + fixedTokens
		ctxLogMediaTrim(req, round, trimmed, before)
		host.Emit(StreamEvent{Kind: "context_compacted", ConvId: req.ConvId, RequestId: req.RequestId,
			Content: fmt.Sprintf("请求体过大,已移除 %d 条历史附图(需要时重新调用工具查看)", trimmed), Silent: true})
	}
	return estMsgs, estForCall
}

// recoverOverflow 在上游判定超窗时执行自救。返回空串表示上下文已压小、调用方应重试同一轮;否则返回给用户看的
// 根因文案(此时已落一条 recovered=false 的埋点),调用方负责发终态事件并退出。
func (p *roundCompactPhase) recoverOverflow(ctx context.Context) string {
	// Compact 的目标是 ctxLimit×60%,故传 5/6 的消息预算即压到 50%。
	forced := p.msgBudget * 5 / 6
	ctxOverflow := WithCompactReason(WithCompactRound(ctx, p.round), "overflow")
	beforeRecovery := EstimateMessagesTokens(*p.messages)
	if removed, covered, summary := p.host.Compact(ctxOverflow, p.req.ConvId, p.baseURL, p.apiKey, p.messages, forced); removed > 0 {
		p.state.resetAfterCompact(*p.messages)
		p.host.Emit(StreamEvent{Kind: "context_compacted", ConvId: p.req.ConvId, RequestId: p.req.RequestId,
			Content:      fmt.Sprintf("上下文超出模型窗口,已强制压缩 %d 条旧消息", removed),
			Summary:      summary,
			CoveredCount: covered,
			Silent:       true})
		if EstimateMessagesTokens(*p.messages) < beforeRecovery {
			ctxLogOverflow(p.req, p.round, true)
			return ""
		}
	}
	// R14 兜底:压缩一条也没删掉(整段对话就是一个超长单回合,没有可整块
	// 移除的旧回合)时,退回强制 microcompact —— 把旧工具结果正文全面占位化
	// (连最近轮次也清,宁可牺牲原文也不能让本轮直接 400 失败),再重试同一轮。
	// 这不是「压缩」而是「抢救」:连续错误只抢救一次。
	if pruned, saved := pruneOldToolResults(*p.messages, len(*p.messages), 1); pruned > 0 {
		ctxLogPrune(p.req, p.round, p.realInput, p.pruneThreshold, pruned, saved)
		p.state.resetAfterCompact(*p.messages)
		p.host.Emit(StreamEvent{Kind: "context_compacted", ConvId: p.req.ConvId, RequestId: p.req.RequestId,
			Content: fmt.Sprintf("上下文超出模型窗口,已强制清理 %d 条旧工具结果(节省约 %d 字符)", pruned, saved), Silent: true})
		if EstimateMessagesTokens(*p.messages) < beforeRecovery {
			ctxLogOverflow(p.req, p.round, true)
			return ""
		}
	}
	// 连工具结果都没得清:明确告知根因,不再是笼统的「模型调用失败」,
	// 同时落一条 recovered=false 的埋点,便于事后统计「超窗且无法自救」的发生率。
	ctxLogOverflow(p.req, p.round, false)
	return "上下文超出模型窗口,且已无可压缩内容或压缩后输入未缩小(可尝试新建对话,或减少附件/记忆/工具结果的体积)"
}
