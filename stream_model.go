package main

import (
	"slices"
	"strings"
)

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
// 未发起请求也未切换过返回空串,引擎据此沿用请求里的模型。
func (a *App) CurrentModel(convId string) string {
	a.convModelMu.Lock()
	defer a.convModelMu.Unlock()
	return a.convModel[convId]
}

// SetConversationThinking 记录某对话当前使用的思考强度(前端切换思考下拉时调用,
// StartStream 也会写入本次请求带的档位)。
//
// 为什么要记:主对话的思考强度只存在于前端对话状态里,而协同 agent 在后端跑;
// 它「跟随主对话的思考强度」必须能在后端读到这个值。level 为空表示清掉记录(回退默认)。
func (a *App) SetConversationThinking(convId, level string) {
	convId = strings.TrimSpace(convId)
	if convId == "" {
		return
	}
	a.convThinkingMu.Lock()
	defer a.convThinkingMu.Unlock()
	lv := strings.TrimSpace(level)
	if lv == "" {
		delete(a.convThinking, convId) // 删除 nil map 也安全
		return
	}
	if a.convThinking == nil {
		a.convThinking = map[string]string{}
	}
	a.convThinking[convId] = lv
}

// CurrentThinking 返回该对话当前记录的思考强度;没有记录(还没发过消息/刚启动)返回空串。
func (a *App) CurrentThinking(convId string) string {
	a.convThinkingMu.Lock()
	defer a.convThinkingMu.Unlock()
	return a.convThinking[convId]
}

// pruneConvModels 清掉对话模型记录里已不在设置模型列表中的项。
//
// 为什么需要:记录一旦残留,引擎每轮都会把它当成「用户刚切换的目标模型」。
// 用户删掉 A 后在同一对话里改用 B 继续时,前端下拉已回退到默认模型 B(见
// App.vue 的 model 计算属性),请求首轮确实是 B,但循环第二轮读到残留的 A 就会
// 切回一个已删除的模型 —— 表现为「对话依然使用 A」。保存设置是模型列表变化的
// 唯一入口,在这里清理即可;set 里补回同名模型属于用户主动行为,那时该对话
// 会按前端回退逻辑重新用上它,不需要这条记录。
func (a *App) pruneConvModels(models []string) {
	a.convModelMu.Lock()
	defer a.convModelMu.Unlock()
	for convId, name := range a.convModel {
		if !slices.Contains(models, name) {
			delete(a.convModel, convId)
		}
	}
}
