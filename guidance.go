package main

/* ================= 引导注入(对话不中断的纠错) ================= */

// InjectGuidance 给指定对话正在进行的回复投递一条「引导」。
//
// 与「停止后再发送」不同,引导不打断本轮:已生成的输出、已执行的工具结果全部保留,
// 引擎在模型下一次请求前把引导作为 user 消息追加进消息序列,模型带着纠错继续同一任务。
// 返回 false 表示该对话当前没有正在运行的回复(前端据此退回普通发送)。
func (a *App) InjectGuidance(convId, text string) bool {
	if a == nil || a.engine == nil {
		return false
	}
	return a.engine.InjectGuidance(convId, text)
}
