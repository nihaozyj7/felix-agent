package main

import (
	"context"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

/* ================= 后台任务测试(background.go) ================= */

// bgCtx 构造带 app / 对话 id / 工作区的工具执行上下文
func bgCtx(ws, convId string, app *App) context.Context {
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	ctx = context.WithValue(ctx, agentCtxKey("convId"), convId)
	return context.WithValue(ctx, agentCtxKey("app"), app)
}

// bgCall 以指定上下文执行工具
func bgCall(t *testing.T, name string, ctx context.Context, args any) (string, error) {
	t.Helper()
	tool := findBuiltinTool(name)
	if tool == nil {
		t.Fatalf("工具 %s 未注册", name)
	}
	return tool.Handler(ctx, marshalArgs(t, args))
}

// bgReadCall / bgWaitCall / bgKillCall 合并成 background(action=...) 后的便捷调用:
// 自动补 action 参数,其余参数原样传。
func bgReadCall(t *testing.T, ctx context.Context, args map[string]any) (string, error) {
	t.Helper()
	args["action"] = "read"
	return bgCall(t, "background", ctx, args)
}

func bgWaitCall(t *testing.T, ctx context.Context, args map[string]any) (string, error) {
	t.Helper()
	args["action"] = "wait"
	return bgCall(t, "background", ctx, args)
}

func bgKillCall(t *testing.T, ctx context.Context, args map[string]any) (string, error) {
	t.Helper()
	args["action"] = "kill"
	return bgCall(t, "background", ctx, args)
}

// extractBgID 从启动返回文本中提取任务 id
func extractBgID(t *testing.T, out string) string {
	t.Helper()
	m := regexp.MustCompile(`bg-\d+`).FindString(out)
	if m == "" {
		t.Fatalf("未能从返回中解析任务 id: %s", out)
	}
	return m
}

// waitBgExited 轮询等待任务退出(最多 within)
func waitBgExited(t *testing.T, a *App, id string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		a.bgMu.Lock()
		bt := a.bgTasks[id]
		a.bgMu.Unlock()
		if bt == nil {
			t.Fatalf("任务 %s 未注册", id)
		}
		bt.mu.Lock()
		exited := bt.exited
		bt.mu.Unlock()
		if exited {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("任务 %s 未在 %s 内退出", id, within)
}

func echoCmd() string {
	if runtime.GOOS == "windows" {
		return "echo hello & echo world"
	}
	return "echo hello; echo world"
}

func slowCmd() string {
	if runtime.GOOS == "windows" {
		return "ping -n 30 127.0.0.1 >nul"
	}
	return "sleep 30"
}

func exit7Cmd() string {
	// pwsh 与 sh 语义一致:脚本里 exit 7 就是退出码 7(cmd 才要 exit /b)
	return "exit 7"
}

// run_command background=true → 启动返回任务 id,输出可读,状态转已退出
func TestBgLifecycle(t *testing.T) {
	app := NewApp()
	ctx := bgCtx(t.TempDir(), "convA", app)

	out, err := bgCall(t, shellToolName(), ctx, map[string]any{
		"command": echoCmd(), "background": true,
	})
	if err != nil {
		t.Fatalf("后台启动失败: %v", err)
	}
	if !strings.Contains(out, "任务 id") {
		t.Fatalf("返回应包含任务 id,got: %s", out)
	}
	id := extractBgID(t, out)
	waitBgExited(t, app, id, 10*time.Second)

	// background(action=read) 读到完整输出与退出状态
	rout, err := bgReadCall(t, ctx, map[string]any{"task_id": id})
	if err != nil {
		t.Fatalf("background read 失败: %v", err)
	}
	if !strings.Contains(rout, "hello") || !strings.Contains(rout, "world") {
		t.Errorf("输出应包含 hello/world,got:\n%s", rout)
	}
	if !strings.Contains(rout, "已退出") {
		t.Errorf("状态应为已退出,got:\n%s", rout)
	}

	// offset 续读:传大 offset 应返回暂无新输出
	rout2, err := bgReadCall(t, ctx, map[string]any{"task_id": id, "offset": 999999})
	if err != nil {
		t.Fatalf("offset 续读失败: %v", err)
	}
	if !strings.Contains(rout2, "暂无新输出") {
		t.Errorf("大 offset 应返回暂无新输出,got:\n%s", rout2)
	}
}

// 长驻进程可被 background(action=kill) 终止;重复 kill 幂等
func TestBgKill(t *testing.T) {
	app := NewApp()
	ctx := bgCtx(t.TempDir(), "convA", app)

	out, err := bgCall(t, shellToolName(), ctx, map[string]any{
		"command": slowCmd(), "background": true,
	})
	if err != nil {
		t.Fatalf("后台启动失败: %v", err)
	}
	id := extractBgID(t, out)
	time.Sleep(300 * time.Millisecond) // 等进程真正起来

	// 确认运行中
	rout, _ := bgReadCall(t, ctx, map[string]any{"task_id": id})
	if !strings.Contains(rout, "运行中") {
		t.Fatalf("长驻进程状态应为运行中,got:\n%s", rout)
	}

	kout, err := bgKillCall(t, ctx, map[string]any{"task_id": id})
	if err != nil {
		t.Fatalf("background kill 失败: %v", err)
	}
	if !strings.Contains(kout, "已终止") {
		t.Errorf("返回应报告已终止,got: %s", kout)
	}

	// 重复 kill:已退出,幂等
	kout2, err := bgKillCall(t, ctx, map[string]any{"task_id": id})
	if err != nil {
		t.Fatalf("重复 kill 失败: %v", err)
	}
	if !strings.Contains(kout2, "已退出") {
		t.Errorf("重复 kill 应报告已退出,got: %s", kout2)
	}
}

// 对话隔离:其他对话不能读/杀本对话的任务
func TestBgConvIsolation(t *testing.T) {
	app := NewApp()
	ctxA := bgCtx(t.TempDir(), "convA", app)
	out, err := bgCall(t, shellToolName(), ctxA, map[string]any{
		"command": echoCmd(), "background": true,
	})
	if err != nil {
		t.Fatalf("后台启动失败: %v", err)
	}
	id := extractBgID(t, out)
	defer bgKillCall(t, ctxA, map[string]any{"task_id": id})

	ctxB := bgCtx(t.TempDir(), "convB", app)
	if _, err := bgReadCall(t, ctxB, map[string]any{"task_id": id}); err == nil || !strings.Contains(err.Error(), "不属于当前对话") {
		t.Fatalf("跨对话 read 应被拒绝,got %v", err)
	}
	if _, err := bgKillCall(t, ctxB, map[string]any{"task_id": id}); err == nil || !strings.Contains(err.Error(), "不属于当前对话") {
		t.Fatalf("跨对话 kill 应被拒绝,got %v", err)
	}

	// 本对话仍可读
	if _, err := bgReadCall(t, ctxA, map[string]any{"task_id": id}); err != nil {
		t.Fatalf("本对话 read 应成功: %v", err)
	}
}

// background(action=wait) 阻塞等待退出并返回退出码
func TestBgWait(t *testing.T) {
	app := NewApp()
	ctx := bgCtx(t.TempDir(), "convA", app)

	out, err := bgCall(t, shellToolName(), ctx, map[string]any{
		"command": exit7Cmd(), "background": true,
	})
	if err != nil {
		t.Fatalf("后台启动失败: %v", err)
	}
	id := extractBgID(t, out)

	wout, err := bgWaitCall(t, ctx, map[string]any{"task_id": id, "timeout": 30})
	if err != nil {
		t.Fatalf("background wait 失败: %v", err)
	}
	if !strings.Contains(wout, "退出码 7") {
		t.Errorf("应报告退出码 7,got:\n%s", wout)
	}
}

// 未知任务 id 报错
func TestBgUnknownTask(t *testing.T) {
	app := NewApp()
	ctx := bgCtx(t.TempDir(), "convA", app)
	if _, err := bgReadCall(t, ctx, map[string]any{"task_id": "bg-nope"}); err == nil {
		t.Fatal("未知任务 id 应报错")
	}
}

// 每对话任务数超限时:只淘汰最旧的已退出任务,删到上限即停,运行中的任务保留
func TestBgRegisterLimit(t *testing.T) {
	app := NewApp()
	// 先注册 20 个已退出任务 + 1 个运行中任务(共 21 个,超限 1 个)
	for i := 0; i < maxBgTasksPerConv; i++ {
		bt := &bgTask{
			id:      fmt.Sprintf("bg-old-%d", i),
			convId:  "convA",
			command: "old",
			started: time.Now().Add(time.Duration(i) * time.Second), // 越早的越旧
			output:  newBGOutput(),
			done:    make(chan struct{}),
		}
		bt.exited = true
		app.registerBgTask(bt)
	}
	alive := &bgTask{
		id:      "bg-alive",
		convId:  "convA",
		command: "alive",
		started: time.Now().Add(100 * time.Second),
		output:  newBGOutput(),
		done:    make(chan struct{}),
	}
	app.registerBgTask(alive) // 触发淘汰

	app.bgMu.Lock()
	total := len(app.bgTasks)
	_, okAlive := app.bgTasks["bg-alive"]
	_, okOldest := app.bgTasks["bg-old-0"] // 最旧的已退出任务应被淘汰
	_, okNewest := app.bgTasks["bg-old-19"]
	app.bgMu.Unlock()
	if total != maxBgTasksPerConv {
		t.Fatalf("超限后任务总数应为 %d,got %d", maxBgTasksPerConv, total)
	}
	if !okAlive {
		t.Error("运行中的任务不应被淘汰")
	}
	if okOldest {
		t.Error("最旧的已退出任务应被淘汰")
	}
	if !okNewest {
		t.Error("较新的已退出任务应保留")
	}
}

/* ---------------- 后台任务的归属与生命周期回收 ---------------- */

// 协同 agent(cl-*)名下的后台任务归到它的主对话:主对话面板看得到、杀得掉,
// background(action=*) 也能读写;其它对话仍然隔离。
func TestBgTaskCollabOwnership(t *testing.T) {
	app := NewApp()
	const mainConv, agentConv = "conv-main-own", "cl-own-test-1"
	collabOwners.Store(agentConv, mainConv)
	t.Cleanup(func() { collabOwners.Delete(agentConv) })

	ctxAgent := bgCtx(t.TempDir(), agentConv, app)
	out, err := bgCall(t, shellToolName(), ctxAgent, map[string]any{
		"command": slowCmd(), "background": true,
	})
	if err != nil {
		t.Fatalf("后台启动失败: %v", err)
	}
	id := extractBgID(t, out)
	time.Sleep(300 * time.Millisecond)

	// 主对话的「后台」面板应列得到它
	list := app.ListBackgroundTasks(mainConv)
	if len(list) != 1 || list[0].Id != id || !list[0].Running {
		t.Fatalf("主对话应看到协同 agent 名下的运行中任务,got %+v", list)
	}
	// 主对话的 background(action=read) 也能读
	ctxMain := bgCtx(t.TempDir(), mainConv, app)
	if _, err := bgReadCall(t, ctxMain, map[string]any{"task_id": id}); err != nil {
		t.Fatalf("主对话应能读取协同 agent 的后台任务: %v", err)
	}
	// 其它对话仍然隔离
	if other := app.ListBackgroundTasks("conv-other-own"); len(other) != 0 {
		t.Fatalf("无关对话不应看到该任务,got %+v", other)
	}
	// 主对话能结束它
	if msg, kerr := app.KillBackgroundTask(mainConv, id); kerr != nil {
		t.Fatalf("主对话应能结束协同 agent 的后台任务: %v", kerr)
	} else if !strings.Contains(msg, "已结束") {
		t.Errorf("返回应报告已结束,got %s", msg)
	}
}

// 删除对话必须终止并移除它名下的后台任务:否则对话已从界面消失,任务却还在跑,
// 关闭保护会数出一个「在任何界面都找不到出处」的后台任务。
func TestDeleteConvReleasesBgTasks(t *testing.T) {
	isolateAppData(t)
	app := NewApp()
	const conv = "conv-bgdel"
	out, err := bgCall(t, shellToolName(), bgCtx(t.TempDir(), conv, app), map[string]any{
		"command": slowCmd(), "background": true,
	})
	if err != nil {
		t.Fatalf("后台启动失败: %v", err)
	}
	id := extractBgID(t, out)
	time.Sleep(300 * time.Millisecond)

	app.bgMu.Lock()
	bt := app.bgTasks[id]
	app.bgMu.Unlock()
	if bt == nil {
		t.Fatalf("任务 %s 未注册", id)
	}
	if _, bg := app.runningTaskCounts(); bg != 1 {
		t.Fatalf("删除前应计入 1 个运行中的后台任务,got %d", bg)
	}

	app.DeleteWorkspace(conv)

	if _, bg := app.runningTaskCounts(); bg != 0 {
		t.Fatalf("删除对话后不应再计入它的后台任务,got %d", bg)
	}
	app.bgMu.Lock()
	_, still := app.bgTasks[id]
	app.bgMu.Unlock()
	if still {
		t.Fatal("删除对话后任务仍留在注册表")
	}
	// 进程本身应被终止
	select {
	case <-bt.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("删除对话后后台进程未被终止")
	}
}

// 对话被「历史保留条数」自动裁剪(ForgetConvRuntime)时同样回收它名下的后台任务,
// 但不删磁盘数据。
func TestForgetConvRuntimeReleasesBgTasks(t *testing.T) {
	isolateAppData(t)
	app := NewApp()
	const conv = "conv-bgprune"
	out, err := bgCall(t, shellToolName(), bgCtx(t.TempDir(), conv, app), map[string]any{
		"command": slowCmd(), "background": true,
	})
	if err != nil {
		t.Fatalf("后台启动失败: %v", err)
	}
	id := extractBgID(t, out)
	time.Sleep(300 * time.Millisecond)
	app.bgMu.Lock()
	bt := app.bgTasks[id]
	app.bgMu.Unlock()

	app.ForgetConvRuntime(conv)

	if _, bg := app.runningTaskCounts(); bg != 0 {
		t.Fatalf("裁剪出历史后不应再计入它的后台任务,got %d", bg)
	}
	if bt == nil {
		t.Fatalf("任务 %s 未注册", id)
	}
	select {
	case <-bt.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("裁剪出历史后后台进程未被终止")
	}
}

/* ---------------- 输出缓冲与行写入器单测 ---------------- */

func TestBgOutputRing(t *testing.T) {
	o := newBGOutput()
	big := strings.Repeat("a", bgBufMaxChars+100)
	if _, err := o.Write([]byte(big)); err != nil {
		t.Fatal(err)
	}
	if o.Len() != bgBufMaxChars {
		t.Fatalf("超出上限后长度应为 %d,got %d", bgBufMaxChars, o.Len())
	}
	// 保留尾部,丢弃头部 100 个
	if got := o.Slice(0); got != strings.Repeat("a", bgBufMaxChars) {
		t.Error("环形缓冲应保留尾部")
	}
	// 再追加小段:总长仍封顶,尾部保留 xyz
	if _, err := o.Write([]byte("xyz")); err != nil {
		t.Fatal(err)
	}
	if o.Len() != bgBufMaxChars {
		t.Fatalf("追加后长度仍应为 %d,got %d", bgBufMaxChars, o.Len())
	}
	if tail := o.Slice(bgBufMaxChars - 3); tail != "xyz" {
		t.Errorf("尾部应保留最近写入的 xyz,got %q", tail)
	}
	if !strings.HasPrefix(o.Slice(0), strings.Repeat("a", 3)) {
		t.Error("开头仍应是更早的 a")
	}
	// 负 offset 按 0 处理;越界 offset 返回空
	o2 := newBGOutput()
	_, _ = o2.Write([]byte("abc"))
	if got := o2.Slice(-1); got != "abc" {
		t.Errorf("负 offset 应按 0 处理,got %q", got)
	}
	if got := o2.Slice(99); got != "" {
		t.Errorf("越界 offset 应返回空,got %q", got)
	}
}

func TestBgLineWriter(t *testing.T) {
	o := newBGOutput()
	w := &bgLineWriter{output: o}
	_, _ = w.Write([]byte("abc\n"))
	_, _ = w.Write([]byte("def")) // 无换行尾部
	w.Flush()
	if got := o.Slice(0); got != "abc\ndef" {
		t.Errorf("行写入结果错误: %q", got)
	}

	// GBK 编码行应转码为 UTF-8
	o2 := newBGOutput()
	w2 := &bgLineWriter{output: o2}
	gbk, _ := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("你好世界"))
	_, _ = w2.Write(append(gbk, '\n'))
	_, _ = w2.Write([]byte("next"))
	w2.Flush()
	got := o2.Slice(0)
	if !strings.Contains(got, "你好世界") || !strings.Contains(got, "next") {
		t.Errorf("GBK 行应转码为 UTF-8,got: %q", got)
	}
}
