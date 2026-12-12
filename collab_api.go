package main

import "strings"

/* ================= 协同 agent 的前端接口 =================
 *
 * 「协同」面板(顶栏入口)用这几个方法:拉快照、以用户身份发消息、销毁。
 * 返回值统一用 string 承载错误(空 = 成功):前端只做 toast,不需要结构化的错误类型。
 */

// CollabListResult 协同面板的一次快照。
type CollabListResult struct {
	Agents []collabAgentView `json:"agents"`
	// Wait 主对话此刻是否正卡在 agent_wait 上(面板显示「正在等待 …」;没有则 null)
	Wait *collabWaitState `json:"wait,omitempty"`
	// Usage 该对话全部协同 agent 的累计用量(含已销毁的):状态栏把总 token 与
	// 缓存命中率按「当前对话的总消耗」合并显示(用户明确要求),上下文占比不合并。
	Usage collabUsage `json:"usage"`
	Error string      `json:"error,omitempty"`
}

// CollabList 返回某主对话下全部协同 agent(新的在前,含消息往来与最近活动)。
func (a *App) CollabList(convId string) CollabListResult {
	m := a.CollabManager()
	if m == nil {
		return CollabListResult{Error: "协同功能未初始化"}
	}
	if strings.TrimSpace(convId) == "" {
		return CollabListResult{}
	}
	return CollabListResult{Agents: m.list(convId), Wait: m.currentWait(convId), Usage: m.usageTotal(convId)}
}

// CollabSendUser 以用户身份给某个协同 agent 发消息(等于主对话的 agent_send),
// 并在它没在跑时唤醒它。
func (a *App) CollabSendUser(convId, agent, text string) string {
	convId = strings.TrimSpace(convId)
	if convId == "" || isCollabConv(convId) {
		return "缺少对话"
	}
	m := a.CollabManager()
	if m == nil {
		return "协同功能未初始化"
	}
	if _, err := m.send(convId, collabMain, strings.TrimSpace(agent), collabKindGuide, text); err != nil {
		return err.Error()
	}
	if _, err := a.collabStart(convId, strings.TrimSpace(agent)); err != nil {
		// 消息已经进了信箱,只是没唤起:把原因告诉用户,不当作失败
		return "消息已投进信箱,但没能唤起它:" + err.Error()
	}
	return ""
}

// CollabRetryAgent 让一个已经停下的协同 agent 从上次中断处继续(保留上下文与
// 已完成的产出),而不是让用户/主对话销毁后重新派单。
func (a *App) CollabRetryAgent(convId, agent string) string {
	convId = strings.TrimSpace(convId)
	agent = strings.TrimSpace(agent)
	if convId == "" || isCollabConv(convId) {
		return "缺少对话"
	}
	m := a.CollabManager()
	if m == nil {
		return "协同功能未初始化"
	}
	if _, err := m.retry(convId, agent); err != nil {
		return err.Error()
	}
	if _, err := a.collabStart(convId, agent); err != nil {
		// 消息已经在它的信箱里,只是没唤起:把原因说清楚,不当作完全失败
		return "已让它继续,但没能唤起它:" + err.Error()
	}
	return ""
}

// CollabStopAll 销毁该对话的全部协同 agent(删除对话时调用),返回销毁数量。
// 删除对话时前端只停主流 + 清队列,不调这里的话 cl-* 会继续在后台跑并写工作区。
func (a *App) CollabStopAll(convId, reason string) int {
	convId = strings.TrimSpace(convId)
	if convId == "" || isCollabConv(convId) {
		return 0
	}
	m := a.CollabManager()
	if m == nil {
		return 0
	}
	if strings.TrimSpace(reason) == "" {
		reason = "对话已删除"
	}
	return m.stopAll(convId, reason)
}

// CollabStopAgent 销毁一个协同 agent(取消正在跑的循环)。
func (a *App) CollabStopAgent(convId, agent string) string {
	convId = strings.TrimSpace(convId)
	m := a.CollabManager()
	if m == nil || convId == "" {
		return "协同功能未初始化"
	}
	v, ok := m.get(convId, strings.TrimSpace(agent))
	if !ok {
		return "没有这个协同 agent"
	}
	m.stop(convId, v.ID, "已由用户销毁")
	return ""
}
