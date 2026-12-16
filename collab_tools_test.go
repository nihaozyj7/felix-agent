package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"felix/agent"
)

/* 协同 agent(R3/R4):主对话侧与协同侧的工具行为。全程不配置 API 密钥,
 * 于是「启动/唤醒」会失败而不会真的打模型 —— 这里测的是工具语义。 */

// collabToolCtx 构造工具执行上下文(宿主 = App,convId = 指定对话)。
func collabToolCtx(a *App, conv string) context.Context {
	ctx := context.WithValue(context.Background(), agent.HostKey, agent.Host(a))
	return context.WithValue(ctx, agent.ConvIdKey, conv)
}

// callCollabTool 调一个内置工具,返回结果文本。
func callCollabTool(t *testing.T, ctx context.Context, name, args string) (string, error) {
	t.Helper()
	tool := findBuiltinTool(name)
	if tool == nil {
		t.Fatalf("未注册的工具 %s", name)
	}
	return tool.Handler(ctx, json.RawMessage(args))
}

func TestAgentToolsRegistered(t *testing.T) {
	for _, name := range []string{"agent_spawn", "agent_send", "agent_inbox", "agent_transcript", "agent_stop", "agent_retry", "agent_ask", "agent_report"} {
		tool := findBuiltinTool(name)
		if tool == nil {
			t.Fatalf("协同工具 %s 未注册", name)
		}
		if tool.Name != name || len(tool.Schema) == 0 {
			t.Fatalf("%s 定义不完整", name)
		}
	}
}

func TestAgentSpawnTool(t *testing.T) {
	a := newCollabTestApp(t)
	ctx := collabToolCtx(a, "main-tool")
	out, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`)
	if err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	// 没配密钥 → 启动失败要在结果里说明(而不是假装在跑)
	if !strings.Contains(out, "已派出协同 agent「写手」") || !strings.Contains(out, "启动失败") {
		t.Fatalf("agent_spawn 输出异常: %s", out)
	}
	// 空任务被拒
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"task":"  "}`); err == nil {
		t.Fatal("空 task 应报错")
	}
}

func TestAgentSendAndInboxTools(t *testing.T) {
	a := newCollabTestApp(t)
	m := a.CollabManager()
	conv := "main-inbox"
	ctx := collabToolCtx(a, conv)
	ag, _ := m.spawn(conv, "写手", "写三章")

	out, err := callCollabTool(t, ctx, "agent_send", `{"agent":"写手","text":"用中文写","kind":"answer"}`)
	if err != nil {
		t.Fatalf("agent_send: %v", err)
	}
	if !strings.Contains(out, "已投进「写手」的信箱") {
		t.Fatalf("agent_send 输出异常: %s", out)
	}
	// 未知目标
	if _, err := callCollabTool(t, ctx, "agent_send", `{"agent":"查无此人","text":"x"}`); err == nil {
		t.Fatal("发信给不存在的 agent 应报错")
	}
	// 协同 → 主的上报:构造一条来信,agent_inbox 应能收到并销账
	if _, err := m.send(conv, ag.ID, collabMain, collabKindReport, "三章写完了"); err != nil {
		t.Fatal(err)
	}
	out, err = callCollabTool(t, ctx, "agent_inbox", `{}`)
	if err != nil {
		t.Fatalf("agent_inbox: %v", err)
	}
	// 状态行:测试环境没配密钥,agent_send 的唤起会失败 → 落「出错」(启动失败可见)
	for _, want := range []string{"## 协同 agent", "写手", "出错", "三章写完了", "[report]"} {
		if !strings.Contains(out, want) {
			t.Fatalf("agent_inbox 缺 %q:\n%s", want, out)
		}
	}
	// 收件箱语义:再查一次不再重复返回
	out, _ = callCollabTool(t, ctx, "agent_inbox", `{}`)
	if strings.Contains(out, "三章写完了") {
		t.Fatalf("来信取走后不应重复返回:\n%s", out)
	}
}

func TestAgentInboxEmpty(t *testing.T) {
	a := newCollabTestApp(t)
	out, err := callCollabTool(t, collabToolCtx(a, "main-empty"), "agent_inbox", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "当前没有协同 agent") {
		t.Fatalf("空收件箱文案异常: %s", out)
	}
}

func TestAgentTranscriptTool(t *testing.T) {
	a := newCollabTestApp(t)
	m := a.CollabManager()
	conv := "main-tr"
	ctx := collabToolCtx(a, conv)
	m.snapshotMainHistory(conv, "两件事一起办", []agent.ChatMsg{{Role: "user", Content: "第一件"}})
	ag, _ := m.spawn(conv, "写手", "写三章")
	m.addTurn(conv, ag.ID, "assistant", "我先列提纲")

	// 读协同 agent
	out, err := callCollabTool(t, ctx, "agent_transcript", `{"agent":"写手","limit":5}`)
	if err != nil {
		t.Fatalf("agent_transcript: %v", err)
	}
	if !strings.Contains(out, "我先列提纲") || !strings.Contains(out, "写三章") {
		t.Fatalf("协同转录缺内容:\n%s", out)
	}
	// 读主对话(协同 agent 视角)
	out, err = callCollabTool(t, collabToolCtx(a, ag.ID), "agent_transcript", `{"agent":"main"}`)
	if err != nil {
		t.Fatalf("读主对话: %v", err)
	}
	if !strings.Contains(out, "第一件") || !strings.Contains(out, "两件事一起办") {
		t.Fatalf("主对话转录缺内容:\n%s", out)
	}
	// 读自己不合法
	if _, err := callCollabTool(t, collabToolCtx(a, ag.ID), "agent_transcript", `{"agent":"`+ag.ID+`"}`); err == nil {
		t.Fatal("协同 agent 读自己应报错")
	}
	// 未知 peer
	if _, err := callCollabTool(t, ctx, "agent_transcript", `{"agent":"查无此人"}`); err == nil {
		t.Fatal("未知 peer 应报错")
	}
}

func TestAgentStopTool(t *testing.T) {
	a := newCollabTestApp(t)
	m := a.CollabManager()
	conv := "main-stop"
	ctx := collabToolCtx(a, conv)
	ag, _ := m.spawn(conv, "写手", "写三章")
	out, err := callCollabTool(t, ctx, "agent_stop", `{"agent":"写手","reason":"不需要了"}`)
	if err != nil {
		t.Fatalf("agent_stop: %v", err)
	}
	if !strings.Contains(out, "已销毁") {
		t.Fatalf("agent_stop 输出异常: %s", out)
	}
	v, _ := m.get(conv, ag.ID)
	if v.Status != collabStatusStopped || v.LastLine != "不需要了" {
		t.Fatalf("销毁状态异常: %+v", v)
	}
	if _, err := callCollabTool(t, ctx, "agent_stop", `{"agent":"查无此人"}`); err == nil {
		t.Fatal("销毁不存在的 agent 应报错")
	}
}

/* ---------------- 协同侧工具(R4) ---------------- */

func TestAgentRetryTool(t *testing.T) {
	a := newCollabTestApp(t)
	m := a.CollabManager()
	conv := "main-retry"
	ctx := collabToolCtx(a, conv)
	ag, _ := m.spawn(conv, "写手", "写三章")
	m.unreadFor(conv, ag.ID) // 清掉派单消息
	// 跑失败了:状态置为 error(真实路径见 collabRun 里 errText != "" 的分支)
	m.setStatus(conv, ag.ID, collabStatusError, "运行失败:上游 502")
	m.beginRun(conv, ag.ID)
	m.endRun(conv, ag.ID, "")

	out, err := callCollabTool(t, ctx, "agent_retry", `{"agent":"写手"}`)
	if err != nil {
		t.Fatalf("agent_retry: %v", err)
	}
	// 没配密钥 → 唤起失败要说明,但「继续」这条引导必须已经进了它的信箱
	if !strings.Contains(out, "接着排进它的信箱") {
		t.Fatalf("agent_retry 输出异常: %s", out)
	}
	msgs := m.unreadFor(conv, ag.ID)
	if len(msgs) != 1 || msgs[0].Kind != collabKindGuide {
		t.Fatalf("应投递一条引导: %+v", msgs)
	}
	// 引导里要说清「接着干、别从头重做」(它是同一个人,不是新派来的)
	for _, want := range []string{"从中断处继续", "不要从头重做"} {
		if !strings.Contains(msgs[0].Text, want) {
			t.Fatalf("重试引导缺 %q: %s", want, msgs[0].Text)
		}
	}
	// 正在跑的不用重试(要改方向用 agent_send)
	m.setStatus(conv, ag.ID, collabStatusRunning, "在跑")
	if _, err := callCollabTool(t, ctx, "agent_retry", `{"agent":"写手"}`); err == nil ||
		!strings.Contains(err.Error(), "正在运行") {
		t.Fatalf("运行中的重试应报错,得到 %v", err)
	}
	// 已销毁的不能重试
	m.stop(conv, ag.ID, "不要了")
	if _, err := callCollabTool(t, ctx, "agent_retry", `{"agent":"写手"}`); err == nil ||
		!strings.Contains(err.Error(), "已被销毁") {
		t.Fatalf("销毁后的重试应报错,得到 %v", err)
	}
	// 协同侧没有重试权
	other, _ := m.spawn(conv, "乙", "任务乙")
	if _, err := callCollabTool(t, collabToolCtx(a, other.ID), "agent_retry", `{"agent":"乙"}`); err == nil {
		t.Fatal("协同 agent 不应能调用 agent_retry")
	}
}

func TestAgentAskTool(t *testing.T) {
	a := newCollabTestApp(t)
	m := a.CollabManager()
	conv := "main-ask"
	ag, _ := m.spawn(conv, "写手", "写三章")
	m.unreadFor(conv, ag.ID) // 清掉派单消息
	ctx := collabToolCtx(a, ag.ID)

	out, err := callCollabTool(t, ctx, "agent_ask", `{"text":"第一章用哪种语气?"}`)
	if err != nil {
		t.Fatalf("agent_ask: %v", err)
	}
	if !strings.Contains(out, "主对话") {
		t.Fatalf("agent_ask 输出异常: %s", out)
	}
	inbox := m.unreadFor(conv, collabMain)
	if len(inbox) != 1 || inbox[0].Kind != collabKindAsk || !strings.Contains(inbox[0].Text, "第一章") {
		t.Fatalf("主对话应收到提问: %+v", inbox)
	}
	// 提问不阻塞:结果里要写明「对方回复会随后到达」
	if !strings.Contains(out, "回复") && !strings.Contains(out, "来信") {
		t.Fatalf("应说明回复会异步到达: %s", out)
	}
	// 主对话调 agent_ask 无意义 → 报错
	if _, err := callCollabTool(t, collabToolCtx(a, conv), "agent_ask", `{"text":"x"}`); err == nil {
		t.Fatal("主对话不应能调用 agent_ask")
	}
}

func TestAgentAskSibling(t *testing.T) {
	a := newCollabTestApp(t)
	m := a.CollabManager()
	conv := "main-ask2"
	me, _ := m.spawn(conv, "甲", "任务甲")
	other, _ := m.spawn(conv, "乙", "任务乙")
	m.unreadFor(conv, other.ID)
	ctx := collabToolCtx(a, me.ID)
	if _, err := callCollabTool(t, ctx, "agent_ask", `{"to":"乙","text":"你那边接口定了吗"}`); err != nil {
		t.Fatalf("问兄弟: %v", err)
	}
	got := m.unreadFor(conv, other.ID)
	if len(got) != 1 || got[0].From != me.ID || got[0].Kind != collabKindNote {
		t.Fatalf("兄弟应收到 note: %+v", got)
	}
}

func TestAgentReportTool(t *testing.T) {
	a := newCollabTestApp(t)
	m := a.CollabManager()
	conv := "main-report"
	ag, _ := m.spawn(conv, "写手", "写三章")
	m.unreadFor(conv, ag.ID)
	ctx := collabToolCtx(a, ag.ID)

	out, err := callCollabTool(t, ctx, "agent_report", `{"text":"三章已写完,在 docs/guide.md","done":true}`)
	if err != nil {
		t.Fatalf("agent_report: %v", err)
	}
	if !strings.Contains(out, "上报") {
		t.Fatalf("agent_report 输出异常: %s", out)
	}
	v, _ := m.get(conv, ag.ID)
	if v.Status != collabStatusDone {
		t.Fatalf("done=true 应把状态置为已完成,得到 %q", v.Status)
	}
	inbox := m.unreadFor(conv, collabMain)
	if len(inbox) != 1 || inbox[0].Kind != collabKindReport {
		t.Fatalf("主对话应收到上报: %+v", inbox)
	}
	// 主对话调 agent_report 无意义
	if _, err := callCollabTool(t, collabToolCtx(a, conv), "agent_report", `{"text":"x"}`); err == nil {
		t.Fatal("主对话不应能调用 agent_report")
	}
}
