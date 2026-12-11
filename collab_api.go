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
	Wait  *collabWaitState `json:"wait,omitempty"`
	Error string           `json:"error,omitempty"`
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
	return CollabListResult{Agents: m.list(convId), Wait: m.currentWait(convId)}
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
