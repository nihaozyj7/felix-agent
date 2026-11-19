package main

import "strings"

/* ================= 运行中切换模型 ================= */

// SetConversationModel 记录某对话当前使用的模型(前端切换模型下拉时调用)。
//
// 为什么宿主侧要另记一份:一次请求 = 一个工具调用循环,循环内每轮都会发起新的
// 模型请求,而 StreamRequest.Model 只是请求开始那一刻的快照。用户在第 N 轮工具
// 执行期间把模型从 A 换成 B 时,若引擎继续用快照,后续轮次仍旧打 A —— 表现就是
// 「切了模型没反应,非得等这条回复整轮跑完才生效」。引擎每轮经 Host.CurrentModel
// 读取这里的最新值,自行决定是否换模型并重算预算口径。
//
// model 为空表示「改用默认模型」:清掉记录,引擎沿用请求里的模型。
func (a *App) SetConversationModel(convId, model string) {
	convId = strings.TrimSpace(convId)
	if convId == "" {
		return
	}
	a.convModelMu.Lock()
	defer a.convModelMu.Unlock()
	name := strings.TrimSpace(model)
	if name == "" {
		delete(a.convModel, convId) // 删除 nil map 也安全
		return
	}
	if a.convModel == nil {
		a.convModel = map[string]string{}
	}
	a.convModel[convId] = name
}

// CurrentModel 返回该对话最近一次切换到的模型(agent.Host 实现)。
// 未切换过返回空串,引擎据此沿用请求里的模型。
func (a *App) CurrentModel(convId string) string {
	a.convModelMu.Lock()
	defer a.convModelMu.Unlock()
	return a.convModel[convId]
}
