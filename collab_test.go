package main

import (
	"strings"
	"testing"

	"felix/agent"
)

/* 协同 agent(R1 核心):建/查/投递/取信/转录/落盘/销毁。
 * 每个用例用独立的临时主对话 id,互不干扰(collabOwners 是包级映射)。 */

func newTestCollab(t *testing.T) (*collabManager, string) {
	t.Helper()
	isolateAppData(t)
	return newCollabManager(), "main-" + t.Name()
}

func TestCollabSpawnCreatesAgentAndTask(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, err := m.spawn(conv, "调研", "查一下 Go 泛型的限制")
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	if ag.ID == "" || ag.Name != "调研" || ag.Status != collabStatusIdle {
		t.Fatalf("新建 agent 状态异常: %+v", ag)
	}
	if !strings.HasPrefix(ag.ID, collabAgentPrefix) {
		t.Fatalf("agent id 应以 %s 开头,得到 %s", collabAgentPrefix, ag.ID)
	}
	// 派单原话必须已经在它的信箱里(未读)
	if !m.hasUnread(conv, ag.ID) {
		t.Fatal("派单后应有未读任务消息")
	}
	// 归属映射:协同 convId → 主对话(工作区/模型靠它共享)
	if main, ok := collabOwnerConv(ag.ID); !ok || main != conv {
		t.Fatalf("归属映射错误: %q ok=%v", main, ok)
	}
	list := m.list(conv)
	if len(list) != 1 || list[0].Name != "调研" {
		t.Fatalf("列表异常: %+v", list)
	}
}

func TestCollabSpawnValidatesTask(t *testing.T) {
	m, conv := newTestCollab(t)
	if _, err := m.spawn(conv, "x", "  "); err == nil {
		t.Fatal("空 task 应报错")
	}
	if _, err := m.spawn("", "x", "do"); err == nil {
		t.Fatal("缺对话 id 应报错")
	}
}

func TestCollabMaxAgents(t *testing.T) {
	m, conv := newTestCollab(t)
	for i := 0; i < collabDefaultMaxAgents; i++ {
		if _, err := m.spawn(conv, "", "任务"); err != nil {
			t.Fatalf("第 %d 个 spawn 失败: %v", i+1, err)
		}
	}
	if _, err := m.spawn(conv, "", "任务"); err == nil ||
		!strings.Contains(err.Error(), "最大允许 5 个协同 agent") {
		t.Fatalf("超出上限应报错并带出实际上限,得到 %v", err)
	}
	// 销毁一个后名额释放
	list := m.list(conv)
	m.stop(conv, list[0].ID, "")
	if _, err := m.spawn(conv, "", "任务"); err != nil {
		t.Fatalf("销毁后应能再派: %v", err)
	}
}

// 上限来自用户设置(0 = 关闭派单);报错要带出当前实际配置值,让模型不再重复尝试。
func TestCollabMaxAgentsSetting(t *testing.T) {
	a := newCollabTestApp(t)
	cfg := defaultSettings()
	cfg.CollabMaxAgents = 2
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	m := a.CollabManager()
	conv := "main-max-setting"
	for i := 0; i < 2; i++ {
		if _, err := m.spawn(conv, "", "任务"); err != nil {
			t.Fatalf("第 %d 个 spawn 失败: %v", i+1, err)
		}
	}
	if _, err := m.spawn(conv, "", "任务"); err == nil ||
		!strings.Contains(err.Error(), "最大允许 2 个协同 agent") ||
		!strings.Contains(err.Error(), "不要再重复尝试") {
		t.Fatalf("超限报错应带出设置上限与停止提示,得到 %v", err)
	}

	cfg.CollabMaxAgents = 0
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := m.spawn("main-max-off", "写手", "任务"); err == nil ||
		!strings.Contains(err.Error(), "已关闭") ||
		!strings.Contains(err.Error(), "最大允许 0 个协同 agent") {
		t.Fatalf("0 应关闭派单并明确报错,得到 %v", err)
	}
}

// done 是终态:发消息/重试都必须直接拒绝,不能把消息留在永远不会消费的信箱里。
func TestCollabDoneRejectsSendAndRetry(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, err := m.spawn(conv, "写手", "任务")
	if err != nil {
		t.Fatal(err)
	}
	m.unreadFor(conv, ag.ID)
	m.setStatus(conv, ag.ID, collabStatusDone, "已上报完成")
	if _, err := m.send(conv, collabMain, ag.ID, collabKindGuide, "再做一点"); err == nil ||
		!strings.Contains(err.Error(), "已上报完成") {
		t.Fatalf("给已完成 agent 发消息应被拒绝,得到 %v", err)
	}
	if _, err := m.retry(conv, ag.ID); err == nil ||
		!strings.Contains(err.Error(), "已上报完成") {
		t.Fatalf("重试已完成 agent 应被拒绝,得到 %v", err)
	}
	if m.hasUnread(conv, ag.ID) {
		t.Fatal("被拒绝的引导不应留在信箱里")
	}
}

func TestCollabDuplicateNameUnique(t *testing.T) {
	m, conv := newTestCollab(t)
	a, _ := m.spawn(conv, "同名", "任务一")
	b, _ := m.spawn(conv, "同名", "任务二")
	if a.Name == b.Name {
		t.Fatalf("重名应自动加序号: %s / %s", a.Name, b.Name)
	}
	if v, ok := m.get(conv, "同名"); !ok || v.ID != a.ID {
		t.Fatalf("按名字应命中第一个: %+v ok=%v", v, ok)
	}
}

func TestCollabSendAndUnreadTake(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, _ := m.spawn(conv, "助手", "任务")
	// 取走 task 消息
	first := m.unreadFor(conv, ag.ID)
	if len(first) != 1 || first[0].Kind != collabKindTask {
		t.Fatalf("应取到一条 task 消息: %+v", first)
	}
	if again := m.unreadFor(conv, ag.ID); len(again) != 0 {
		t.Fatalf("取走应销账,不应重复返回: %+v", again)
	}
	// 协同 → 主:上报
	if _, err := m.send(conv, ag.ID, collabMain, collabKindReport, "做完了"); err != nil {
		t.Fatalf("上报失败: %v", err)
	}
	inbox := m.unreadFor(conv, collabMain)
	if len(inbox) != 1 || inbox[0].Text != "做完了" {
		t.Fatalf("主对话应收到上报: %+v", inbox)
	}
	// 发给不存在的 agent:报错
	if _, err := m.send(conv, collabMain, "不存在的名字", collabKindGuide, "hi"); err == nil {
		t.Fatal("目标不存在应报错")
	}
	// 已销毁的 agent 不能再收消息
	m.stop(conv, ag.ID, "")
	if _, err := m.send(conv, collabMain, ag.ID, collabKindGuide, "hi"); err == nil {
		t.Fatal("已销毁的 agent 应拒收")
	}
}

func TestCollabTranscriptBothSides(t *testing.T) {
	m, conv := newTestCollab(t)
	m.snapshotMainHistory(conv, "把这两件事分头办", []agent.ChatMsg{
		{Role: "user", Content: "第一件事"},
		{Role: "assistant", Content: "明白"},
	})
	ag, _ := m.spawn(conv, "助手", "把第一件事办完")
	m.addTurn(conv, ag.ID, "assistant", "我先看文件")

	mainLines, err := m.transcript(conv, collabMain, 10)
	if err != nil {
		t.Fatalf("读主对话失败: %v", err)
	}
	joined := strings.Join(mainLines, "\n")
	if !strings.Contains(joined, "第一件事") || !strings.Contains(joined, "把这两件事分头办") {
		t.Fatalf("主对话转录缺内容: %s", joined)
	}
	agentLines, err := m.transcript(conv, ag.ID, 10)
	if err != nil {
		t.Fatalf("读协同对话失败: %v", err)
	}
	if !strings.Contains(strings.Join(agentLines, "\n"), "我先看文件") {
		t.Fatalf("协同转录缺内容: %v", agentLines)
	}
	// limit 生效:只取尾部
	tail, _ := m.transcript(conv, collabMain, 1)
	if len(tail) != 1 {
		t.Fatalf("limit=1 应只返回一条: %v", tail)
	}
	// 未知 peer
	if _, err := m.transcript(conv, "查无此人", 5); err == nil {
		t.Fatal("未知 peer 应报错")
	}
}

func TestCollabPersistAndReloadResetsRunning(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, _ := m.spawn(conv, "助手", "任务")
	m.setStatus(conv, ag.ID, collabStatusRunning, "跑起来了")
	m.unreadFor(conv, ag.ID)

	// 新实例 = 进程重启后重新读盘
	m2 := newCollabManager()
	list := m2.list(conv)
	if len(list) != 1 {
		t.Fatalf("重启后应读到历史 agent: %+v", list)
	}
	if list[0].Status != collabStatusStopped {
		t.Fatalf("重启后运行态应回退为 stopped,得到 %q", list[0].Status)
	}
	if v, ok := m2.get(conv, ag.ID); !ok || len(v.Messages) == 0 {
		t.Fatal("重启后应保留消息往来")
	}
}

func TestCollabStopCancels(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, _ := m.spawn(conv, "助手", "任务")
	canceled := false
	m.bindRun(conv, ag.ID, "req-1", func() { canceled = true })
	if !m.stop(conv, ag.ID, "用户销毁") {
		t.Fatal("stop 应返回 true")
	}
	if !canceled {
		t.Fatal("stop 应取消正在运行的循环")
	}
	v, _ := m.get(conv, ag.ID)
	if v.Status != collabStatusStopped || v.LastLine != "用户销毁" {
		t.Fatalf("销毁后状态异常: %+v", v)
	}
	if m.stop(conv, "不存在", "") {
		t.Fatal("不存在的 agent 应返回 false")
	}
}

func TestCollabTurnKeepsTail(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, _ := m.spawn(conv, "助手", "任务")
	for i := 0; i < collabTurnKeep+10; i++ {
		m.addTurn(conv, ag.ID, "assistant", "第"+string(rune('a'+i%26))+"轮")
	}
	v, _ := m.get(conv, ag.ID)
	if len(v.Turns) > collabTurnKeep {
		t.Fatalf("历史应截断到 %d 条,得到 %d", collabTurnKeep, len(v.Turns))
	}
}
