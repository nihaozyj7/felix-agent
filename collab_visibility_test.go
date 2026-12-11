package main

import (
	"strings"
	"testing"

	"felix/agent"
)

/* 协同 agent 的过程可见性:面板「过程」「输出」页的数据源。
 *
 * 用户对协同 agent 的明确要求是「不能是黑箱」——这些用例守住的是
 * 「面板能拿到什么」:过程日志(环形)、token 用量、工具调用次数、
 * 正在生成的正文尾部、本轮耗时与收尾后的正文。 */

func TestCollabProcessLogLifecycle(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, err := m.spawn(conv, "写手", "写三章文档")
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	// 派单本身要留痕:面板一打开就有东西看,而不是空白
	got, ok := m.get(conv, ag.ID)
	if !ok || len(got.Log) == 0 {
		t.Fatal("派出后应有至少一条过程日志")
	}
	if !strings.Contains(got.Log[0].Text, "已派出") {
		t.Fatalf("首条日志应是派出记录: %+v", got.Log[0])
	}

	m.beginRun(conv, ag.ID)
	run, _ := m.get(conv, ag.ID)
	if run.RunStartedAt == 0 {
		t.Fatal("beginRun 后应能拿到本轮开始时刻(面板据此实时显示已跑 Ns)")
	}

	m.logLine(conv, ag.ID, collabLogTool, "调用 read")
	m.setLive(conv, ag.ID, "正在写的正文")
	m.addUsage(conv, ag.ID, &agent.Usage{PromptTokens: 1200, CompletionTokens: 340})
	m.noteToolCall(conv, ag.ID, "read")
	m.noteToolCall(conv, ag.ID, "ls")

	mid, _ := m.get(conv, ag.ID)
	if !strings.Contains(mid.Live, "正在写的正文") {
		t.Fatalf("正在生成的正文尾部应进快照: %q", mid.Live)
	}
	if mid.Usage.PromptTokens != 1200 || mid.Usage.CompletionTokens != 340 {
		t.Fatalf("用量累计错误: %+v", mid.Usage)
	}
	if mid.ToolCalls != 2 {
		t.Fatalf("工具调用次数错误: %d", mid.ToolCalls)
	}
	// 面板「工具调用」一行只给名字:顺序按调用先后,新一轮开始清空
	if len(mid.RecentTools) != 2 || mid.RecentTools[0] != "read" || mid.RecentTools[1] != "ls" {
		t.Fatalf("最近工具名记录错误: %+v", mid.RecentTools)
	}
	if len(mid.Log) < 2 {
		t.Fatalf("过程日志应累积: %+v", mid.Log)
	}

	// 收尾:运行态清掉,正文记住(面板「输出」页要看)
	m.endRun(conv, ag.ID, "三章写完了")
	done, _ := m.get(conv, ag.ID)
	if done.RunStartedAt != 0 || done.Live != "" {
		t.Fatalf("收尾后不该留着运行态: run=%d live=%q", done.RunStartedAt, done.Live)
	}
	if done.LastReply != "三章写完了" {
		t.Fatalf("正文应记为最近一轮输出: %q", done.LastReply)
	}
}

func TestCollabProcessLogRing(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, err := m.spawn(conv, "写手", "任务")
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	for i := 0; i < collabLogKeep+80; i++ {
		m.logLine(conv, ag.ID, collabLogTool, "行")
	}
	v, ok := m.get(conv, ag.ID)
	if !ok {
		t.Fatal("agent 丢了")
	}
	// 快照只带尾部 collabLogViewMax 行(全量快照给面板重开用,不能无限大)
	if len(v.Log) > collabLogViewMax {
		t.Fatalf("快照日志应是尾部 %d 行,得到 %d 行", collabLogViewMax, len(v.Log))
	}
	// 内存里也必须是环形的(否则长跑的 agent 会把进程内存耗掉)
	m.mu.Lock()
	raw := len(m.states[conv].Agents[0].Log)
	m.mu.Unlock()
	if raw > collabLogKeep {
		t.Fatalf("日志未按 %d 行环形截断,实际 %d 行", collabLogKeep, raw)
	}
}

func TestCollabStopClosesRunState(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, err := m.spawn(conv, "写手", "任务")
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	m.beginRun(conv, ag.ID)
	m.setLive(conv, ag.ID, "写了一半")
	if !m.stop(conv, ag.ID, "用户不要了") {
		t.Fatal("stop 应成功")
	}
	v, _ := m.get(conv, ag.ID)
	if v.RunStartedAt != 0 || v.Live != "" {
		t.Fatalf("销毁后不该留着运行态: run=%d live=%q", v.RunStartedAt, v.Live)
	}
	if !strings.Contains(v.LastLine, "用户不要了") {
		t.Fatalf("销毁原因应显示在面板上: %q", v.LastLine)
	}
	last := v.Log[len(v.Log)-1]
	if last.Kind != collabLogStatus || !strings.Contains(last.Text, "已销毁") {
		t.Fatalf("销毁应在过程日志里留痕: %+v", last)
	}
}

func TestCollabDeliveryAppearsInLog(t *testing.T) {
	m, conv := newTestCollab(t)
	ag, err := m.spawn(conv, "写手", "任务")
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	if _, err := m.send(conv, collabMain, ag.ID, collabKindGuide, "改一下标题"); err != nil {
		t.Fatalf("发消息失败: %v", err)
	}
	v, _ := m.get(conv, ag.ID)
	found := false
	for _, l := range v.Log {
		if l.Kind == collabLogMsg && strings.Contains(l.Text, "改一下标题") {
			found = true
		}
	}
	if !found {
		t.Fatalf("来信应进过程日志(面板「过程」页要能一路看下来): %+v", v.Log)
	}
}
