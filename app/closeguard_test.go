package main

import (
	"testing"
)

/* ================= 关闭保护测试(closeguard.go) ================= */

// 无任务时不计入关闭保护:两项都为 0
func TestRunningTaskCountsEmpty(t *testing.T) {
	app := NewApp()
	streams, bg := app.runningTaskCounts()
	if streams != 0 || bg != 0 {
		t.Fatalf("空应用应无进行中任务,得到 streams=%d bg=%d", streams, bg)
	}
	if app.quitAlreadyConfirmed() {
		t.Fatal("初始状态不应是「已确认关闭」")
	}
}

// 运行中的后台任务计入;已退出的不计入
func TestRunningTaskCountsBackground(t *testing.T) {
	app := NewApp()
	running := &bgTask{id: "bg-1", convId: "c1", command: "game.exe", pid: 1234}
	exited := &bgTask{id: "bg-2", convId: "c1", command: "done.exe", pid: 5678, exited: true, exitCode: 0}
	app.bgTasks[running.id] = running
	app.bgTasks[exited.id] = exited

	_, bg := app.runningTaskCounts()
	if bg != 1 {
		t.Fatalf("应只统计运行中的任务(1 个),得到 %d", bg)
	}

	// 任务退出后不再计入
	running.mu.Lock()
	running.exited = true
	running.mu.Unlock()
	if _, bg = app.runningTaskCounts(); bg != 0 {
		t.Fatalf("任务已退出,不应再计入,得到 %d", bg)
	}
}

// 关闭拦截判定:有任务进行中拦下,确认后放行
func TestShouldBlockClose(t *testing.T) {
	app := NewApp()
	if block, _, _ := app.shouldBlockClose(); block {
		t.Fatal("无任务时不应拦下关闭")
	}

	app.bgTasks["bg-1"] = &bgTask{id: "bg-1", convId: "c1", command: "game.exe", pid: 1234}
	block, _, bg := app.shouldBlockClose()
	if !block || bg != 1 {
		t.Fatalf("有运行中的后台任务时应拦下关闭,得到 block=%v bg=%d", block, bg)
	}

	// 用户确认「仍然关闭」后不再拦截(即便任务还在跑)
	app.quitConfirmed.Store(true)
	if block, _, _ := app.shouldBlockClose(); block {
		t.Fatal("用户已确认关闭,不应再次拦下")
	}
}

// emitCloseConfirm 在没有窗口上下文(纯测试)时不得 panic
func TestEmitCloseConfirmWithoutContext(t *testing.T) {
	app := NewApp()
	app.emitCloseConfirm(1, 2) // a.ctx 为 nil:应安全返回
}
