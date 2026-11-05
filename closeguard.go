package main

import (
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

/* ================= 关闭保护:有进行中的任务时二次确认 =================
 *
 * 关闭窗口(标题栏关闭按钮 / Alt+F4 / 任务栏关闭)统一走 Wails 的 OnBeforeClose,
 * 因此拦截与放行都在宿主侧完成:有进行中的任务时先不让关,推事件让前端弹确认框,
 * 用户点「仍然关闭」再调 ConfirmQuit 放行(main.go 里据此跳过拦截)。
 */

// closeConfirmTopic 关闭被拦截时推给前端的事件主题
const closeConfirmTopic = "app:close-confirm"

// CloseConfirmEvent 关闭被拦截的载荷(前端据此说明「还有什么在跑」)
type CloseConfirmEvent struct {
	// Streams 正在生成回复的对话数(流式请求仍在跑)
	Streams int `json:"streams"`
	// BgTasks 运行中的后台任务数(run_command background:true 启动的进程)
	BgTasks int `json:"bgTasks"`
}

// runningTaskCounts 统计进行中的任务数:正在生成回复的流、正在运行的后台任务。
func (a *App) runningTaskCounts() (streams, bgTasks int) {
	streams = a.engine.RunningCount()
	a.bgMu.Lock()
	defer a.bgMu.Unlock()
	for _, t := range a.bgTasks {
		t.mu.Lock()
		exited := t.exited
		t.mu.Unlock()
		if !exited {
			bgTasks++
		}
	}
	return streams, bgTasks
}

// quitAlreadyConfirmed 用户是否已确认「仍然关闭」(确认后不再拦截)。
func (a *App) quitAlreadyConfirmed() bool { return a.quitConfirmed.Load() }

// shouldBlockClose 关闭是否应被拦下:有进行中的任务、且用户还没确认过。
// 命中时同时返回任务明细,供前端说明「还有什么在跑」。
func (a *App) shouldBlockClose() (block bool, streams, bgTasks int) {
	if a.quitAlreadyConfirmed() {
		return false, 0, 0
	}
	streams, bgTasks = a.runningTaskCounts()
	return streams+bgTasks > 0, streams, bgTasks
}

// emitCloseConfirm 把「关闭被拦下」与任务明细推给前端,由前端弹确认框。
func (a *App) emitCloseConfirm(streams, bgTasks int) {
	if a.ctx == nil {
		return
	}
	runtime.EventsEmit(a.ctx, closeConfirmTopic, CloseConfirmEvent{Streams: streams, BgTasks: bgTasks})
}

// ConfirmQuit 用户确认「仍然关闭」后调用:放行关闭并退出应用。
// 暴露给前端绑定,前端确认框的「仍然关闭」按钮即调用本方法。
func (a *App) ConfirmQuit() {
	a.quitConfirmed.Store(true)
	if a.ctx == nil {
		return
	}
	runtime.Quit(a.ctx)
}
