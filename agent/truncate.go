package agent

import "strings"

// hardTruncationReason 判断本轮回复是否被「硬性截断」,返回空串表示未发现。
// 硬性截断指上游/传输层明确给出的未完成信号,与模型的措辞无关:
//   - finish_reason=length:输出撞上了 max_tokens 上限;
//   - 流没有收到 SSE 终止标记 [DONE]:连接被上游/网关提前关闭
//     (实测网关写到底就关连接,felix 侧 scanner 无错、静默结束)。
//
// 这类中断属于可恢复的故障,续跑不受用户的「自动续跑」开关约束——开关只决定
// 要不要额外花一次模型调用做语义判定(见 abnormalEndReason),不该连带把硬故障
// 也一起关掉:否则回复会停在半句话上被当成正常结束(实测踩过:autoContinue=false
// 时,56 秒后被上游截断的引子「现在重写设置面板:…配置:」被原样 emit 成 done,
// 前端没有任何中断提示)。
func hardTruncationReason(resp *Resp) string {
	if resp == nil {
		return ""
	}
	// 先判 length:上游可能在同一个 chunk 里给出 finish_reason=length 后
	// 直接断开(没有 [DONE]),此时报「长度限制」比报「连接断开」更准确。
	if resp.FinishReason == "length" {
		return "回复因长度限制被截断"
	}
	if !resp.StreamDone && resp.FinishReason == "" {
		// 有 finish_reason 但没发 [DONE] 的兼容实现属于正常收尾(见
		// TestRunAgentNoRetryWhenFinishReasonPresent),只有两者都缺才算断流。
		return "流式连接提前断开,回复未正常收尾"
	}
	return ""
}

// abnormalEndReason 判定本轮回复是否异常中断,返回理由(空串=按正常结束处理)。
// 分两级:
//  1. 硬性截断(hardTruncationReason):无条件续跑,与 autoContinue 开关无关;
//  2. 语义判定:仅当开关打开且正文够长时调用 judge(一次轻量模型调用),
//     判断「话有没有说完」。judge 为 nil 表示不做语义判定。
func abnormalEndReason(resp *Resp, autoContinue bool, judge func() (bool, string)) string {
	if reason := hardTruncationReason(resp); reason != "" {
		return reason
	}
	// 本地确定性规则:上游把流「正常」收尾了,但正文停在半句话上(如以冒号结尾)。
	// 这类截断不花模型调用、判据极强,因此同样不交给开关决定。
	if ok, reason := truncationHeuristic(resp.Content); ok {
		return reason
	}
	if !autoContinue || judge == nil || len([]rune(resp.Content)) < autoContinueMinText {
		return ""
	}
	ok, reason := judge()
	if !ok {
		return ""
	}
	if strings.TrimSpace(reason) == "" {
		return "回复疑似未说完"
	}
	return reason
}

// truncationNoticeReason 只用确定性规则(不花模型调用)判断正文是否被截断,
// 供「续跑次数已用尽」时给用户可见提示。
func truncationNoticeReason(resp *Resp) string {
	if reason := hardTruncationReason(resp); reason != "" {
		return reason
	}
	if ok, reason := truncationHeuristic(resp.Content); ok {
		return reason
	}
	return ""
}

// hasContinueSeed 本轮是否留下了可续跑的内容种子。
// 只有思考没有正文的轮次(思考到一半被截断)也算:不续跑的话用户只会看到
// 「(模型未返回内容)」,完全无从知道发生了什么。
func hasContinueSeed(resp *Resp) bool {
	return strings.TrimSpace(resp.Content) != "" || strings.TrimSpace(resp.Reasoning) != ""
}
