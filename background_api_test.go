package main

import (
	"strings"
	"testing"
	"time"
)

/* ================= 前端「后台任务」面板 API 测试(ListBackgroundTasks / KillBackgroundTask) =================
 *
 * 面板只读本对话的任务快照,并按运行中优先排序;结束按钮与 background(action=kill)
 * 走同一套终止口径。这里覆盖:列表内容与排序、对话隔离、手动结束、已退出任务的幂等。
 */

// 列表:只返回本对话任务,运行中的排在前面,已退出的排在后面
func TestListBackgroundTasks(t *testing.T) {
	app := NewApp()
	ctxA := bgCtx(t.TempDir(), "convA", app)

	// 一个很快退出的任务
	out, err := bgCall(t, shellToolName(), ctxA, map[string]any{
		"command": echoCmd(), "background": true,
	})
	if err != nil {
		t.Fatalf("后台启动失败: %v", err)
	}
	doneID := extractBgID(t, out)

	// 一个长驻任务
	out, err = bgCall(t, shellToolName(), ctxA, map[string]any{
		"command": slowCmd(), "background": true,
	})
	if err != nil {
		t.Fatalf("后台启动失败: %v", err)
	}
	slowID := extractBgID(t, out)
	defer func() { _, _ = app.KillBackgroundTask("convA", slowID) }()
	waitBgExited(t, app, doneID, 10*time.Second)
	time.Sleep(300 * time.Millisecond) // 等长驻进程真正起来

	list := app.ListBackgroundTasks("convA")
	if len(list) != 2 {
		t.Fatalf("应列出 2 个任务,got %d: %+v", len(list), list)
	}
	if list[0].Id != slowID || !list[0].Running {
		t.Fatalf("运行中的任务应排在首位且 Running=true,got %+v", list[0])
	}
	if list[0].Command == "" || list[0].Pid <= 0 || list[0].StartedMs <= 0 || !strings.Contains(list[0].Status, "运行中") {
		t.Fatalf("运行中任务的快照字段不完整: %+v", list[0])
	}
	if list[1].Id != doneID || list[1].Running {
		t.Fatalf("已退出的任务应排在后面且 Running=false,got %+v", list[1])
	}

	// 其他对话看不到本对话的任务
	if other := app.ListBackgroundTasks("convB"); len(other) != 0 {
		t.Fatalf("其他对话不应看到任务,got %+v", other)
	}
	// 空对话 id 视为不筛选
	if all := app.ListBackgroundTasks(""); len(all) != 2 {
		t.Fatalf("空 convId 应返回全部任务,got %d", len(all))
	}
}

// 手动结束:运行中的任务被终止,重复调用幂等;跨对话拒绝
func TestKillBackgroundTaskAPI(t *testing.T) {
	app := NewApp()
	ctx := bgCtx(t.TempDir(), "convA", app)
	out, err := bgCall(t, shellToolName(), ctx, map[string]any{
		"command": slowCmd(), "background": true,
	})
	if err != nil {
		t.Fatalf("后台启动失败: %v", err)
	}
	id := extractBgID(t, out)
	time.Sleep(300 * time.Millisecond)

	if _, err := app.KillBackgroundTask("convB", id); err == nil || !strings.Contains(err.Error(), "不属于当前对话") {
		t.Fatalf("跨对话结束应被拒绝,got %v", err)
	}

	msg, err := app.KillBackgroundTask("convA", id)
	if err != nil {
		t.Fatalf("结束任务失败: %v", err)
	}
	if !strings.Contains(msg, "已结束") {
		t.Errorf("返回应报告已结束,got %s", msg)
	}
	// 结束后状态转已退出
	list := app.ListBackgroundTasks("convA")
	if len(list) != 1 || list[0].Running {
		t.Fatalf("结束后任务应为已退出,got %+v", list)
	}

	// 幂等:再结束一次只报告已退出
	msg2, err := app.KillBackgroundTask("convA", id)
	if err != nil {
		t.Fatalf("重复结束不应报错,got %v", err)
	}
	if !strings.Contains(msg2, "已退出") {
		t.Errorf("重复结束应报告已退出,got %s", msg2)
	}

	// 不存在的任务 id
	if _, err := app.KillBackgroundTask("convA", "bg-not-exist"); err == nil || !strings.Contains(err.Error(), "未找到") {
		t.Fatalf("未知任务应报未找到,got %v", err)
	}
}
