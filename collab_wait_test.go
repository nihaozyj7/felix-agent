package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"felix/agent"
)

/* 协同 agent(R5):agent_wait —— 主对话阻塞等待协同 agent 的事件。
 *
 * 这些用例全部走「不配 API 密钥」的路径:协同 agent 不会被真的唤醒,
 * 事件由测试直接往信箱/状态里投,验证等待的判定与唤醒语义。 */

func TestAgentWaitRegisteredAndMainOnly(t *testing.T) {
	tool := findBuiltinTool("agent_wait")
	if tool == nil {
		t.Fatal("agent_wait 未注册")
	}
	// 阻塞等待:既不只读、也不受引擎 300s 硬超时限制
	if tool.ReadOnly {
		t.Fatal("agent_wait 会取走未读信,不能标记为只读")
	}
	if !tool.NoTimeout {
		t.Fatal("agent_wait 要自己控制等待上限,应标记 NoTimeout")
	}
	// 协同侧看不到它:两个协同 agent 互相等会一起卡死
	a := newCollabTestApp(t)
	h := &collabHost{app: a, mainConv: "main-wait", agentId: "cl-x"}
	if _, ok := h.FindTool("agent_wait"); ok {
		t.Fatal("协同 agent 不该看到 agent_wait")
	}
	if _, err := h.ExecuteTool(collabToolCtx(a, "cl-x"), "agent_wait", []byte(`{}`)); err == nil {
		t.Fatal("协同 agent 调用 agent_wait 应报错")
	}
}

func TestAgentWaitImmediateOnDone(t *testing.T) {
	a := newCollabTestApp(t)
	ctx := collabToolCtx(a, "main-wait-done")
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	m := a.CollabManager()
	v, _ := m.get("main-wait-done", "写手")
	m.setStatus("main-wait-done", v.ID, collabStatusDone, "已上报完成")

	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"done","timeout_sec":5}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("目标已完成时应立刻返回,实际等了 %v", el)
	}
	if !strings.Contains(out, "等到了") || !strings.Contains(out, "已完成") {
		t.Fatalf("等待结果异常: %s", out)
	}
}

func TestAgentWaitWakesOnReport(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-report"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	m := a.CollabManager()
	v, _ := m.get(conv, "写手")

	// 150ms 后上报:等待必须被这个事件唤醒(而不是靠超时后才去查)
	go func() {
		time.Sleep(150 * time.Millisecond)
		_, _ = m.send(conv, v.ID, collabMain, collabKindReport, "三章写完,文件在 docs/")
	}()

	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"report","timeout_sec":10}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	el := time.Since(start)
	if el > 3*time.Second {
		t.Fatalf("上报后应立刻唤醒,实际等了 %v", el)
	}
	if !strings.Contains(out, "等到了") || !strings.Contains(out, "上报或提问") {
		t.Fatalf("等待结果异常: %s", out)
	}
	// 未读来信顺手取走:返回里要有正文,且信箱里不再有未读
	if !strings.Contains(out, "三章写完") {
		t.Fatalf("回报正文应随等待结果一起返回: %s", out)
	}
	if m.hasUnread(conv, collabMain) {
		t.Fatal("等待返回后不该还留着未读")
	}
}

func TestAgentWaitTimeout(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-timeout"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"*","event":"done","timeout_sec":1}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if strings.Contains(out, "等到了") {
		t.Fatalf("没有事件时不该报告等到: %s", out)
	}
	if !strings.Contains(out, "它们现在的状态") || !strings.Contains(out, "写手") {
		t.Fatalf("超时也要给出目标现状: %s", out)
	}
	if !strings.Contains(out, "还在推进") || !strings.Contains(out, "不要用 agent_inbox 反复轮询") {
		t.Fatalf("超时提示应引导继续等待/做别的事: %s", out)
	}
}

// 目标已经全部终结时不该空等到超时:立刻告诉主对话「不会有新事件了」。
func TestAgentWaitTerminalNoEvents(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-terminal"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	m := a.CollabManager()
	v, _ := m.get(conv, "写手")
	m.stop(conv, v.ID, "不要了")

	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"round","timeout_sec":8}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("目标已终结应立刻返回,实际等了 %v", el)
	}
	if !strings.Contains(out, "都已经结束") {
		t.Fatalf("应说明不会有新事件: %s", out)
	}
}

func TestAgentWaitCtxCancel(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-cancel"
	if _, err := callCollabTool(t, collabToolCtx(a, conv), "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	// 用户点「停止」= 取消 ctx:等待必须立刻结束(不能把工具调用挂到超时)
	ctx, cancel := context.WithCancel(collabToolCtx(a, conv))
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	if _, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"round","timeout_sec":10}`); err == nil {
		t.Fatal("ctx 取消时 agent_wait 应返回错误")
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("ctx 取消后应立即返回,实际等了 %v", el)
	}
	// 取消后不能残留「主对话正在等待」
	if w := a.CollabManager().currentWait(conv); w != nil {
		t.Fatalf("取消后仍残留等待状态: %+v", w)
	}
}

// 等待状态要能被面板看到(不然主 agent 卡在等待上,界面一片安静 = 黑箱)。
func TestCollabListExposesWait(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-view"
	if _, err := callCollabTool(t, collabToolCtx(a, conv), "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	ctx, cancel := context.WithCancel(collabToolCtx(a, conv))
	defer cancel()
	done := make(chan struct{})
	go func() {
		_, _ = callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"report","timeout_sec":20}`)
		close(done)
	}()
	// 等到进入等待态(最多 2s)
	var w *collabWaitState
	for i := 0; i < 40; i++ {
		time.Sleep(50 * time.Millisecond)
		if got := a.CollabList(conv).Wait; got != nil {
			w = got
			break
		}
	}
	if w == nil {
		t.Fatal("CollabList 看不到「主对话正在等待」")
	}
	if w.Event != collabWaitReport || !strings.Contains(w.Summary, "写手") || w.Since == 0 {
		t.Fatalf("等待状态内容不对: %+v", w)
	}
	// 结束(取消)后必须清掉
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("取消后等待没有退出")
	}
	if got := a.CollabList(conv).Wait; got != nil {
		t.Fatalf("等待结束后 CollabList 仍报等待: %+v", got)
	}
}

// 多个目标:任意一个满足即可(名字用逗号分隔)。
func TestAgentWaitAnyOfMultiple(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-multi"
	ctx := collabToolCtx(a, conv)
	for _, n := range []string{"甲", "乙"} {
		if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"`+n+`","task":"干活"}`); err != nil {
			t.Fatalf("agent_spawn %s: %v", n, err)
		}
	}
	m := a.CollabManager()
	second, _ := m.get(conv, "乙")
	go func() {
		time.Sleep(120 * time.Millisecond)
		m.setStatus(conv, second.ID, collabStatusDone, "已上报完成")
	}()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"甲, 乙","event":"done","timeout_sec":8}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if !strings.Contains(out, "「乙」") {
		t.Fatalf("应报告是「乙」命中了条件: %s", out)
	}
}

// 只查一次(timeout_sec = -1):立即返回现状,不留等待状态。
func TestAgentWaitOnceMode(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-once"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"event":"report","timeout_sec":-1}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("只查一次应立即返回,实际等了 %v", el)
	}
	if !strings.Contains(out, "只查一次") {
		t.Fatalf("应说明这是只查一次: %s", out)
	}
	if w := a.CollabManager().currentWait(conv); w != nil {
		t.Fatalf("只查一次不该留下等待状态: %+v", w)
	}
}

// event 支持逗号分隔的多个事件(「等它的上报或者收工」),未知值退化成 any。
func TestCollabWaitEventsParse(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", []string{collabWaitAny}},
		{"report", []string{collabWaitReport}},
		{"report,done", []string{collabWaitReport, collabWaitDone}},
		{"report，done、message", []string{collabWaitReport, collabWaitDone, collabWaitMessage}},
		{"report,report", []string{collabWaitReport}},
		{"report,any", []string{collabWaitAny}},
		{"胡写的", []string{collabWaitAny}},
		{"上报", []string{collabWaitReport}},
	}
	for _, c := range cases {
		got := collabWaitEventsOf(c.in)
		if len(got) != len(c.want) {
			t.Fatalf("%q → %v,期望 %v", c.in, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("%q → %v,期望 %v", c.in, got, c.want)
			}
		}
	}
	if got := collabWaitEventsText([]string{collabWaitReport, collabWaitDone}); !strings.Contains(got, "上报") || !strings.Contains(got, "收工") {
		t.Fatalf("多事件文案异常: %s", got)
	}
}

// 没有协同 agent 时等谁都不合理:直接报错(而不是等到超时)。
func TestAgentWaitNoAgents(t *testing.T) {
	a := newCollabTestApp(t)
	if _, err := callCollabTool(t, collabToolCtx(a, "main-wait-none"), "agent_wait", `{"timeout_sec":5}`); err == nil {
		t.Fatal("没有协同 agent 时 agent_wait 应报错")
	}
	// 指名一个不存在的 agent 也要报错
	if _, err := callCollabTool(t, collabToolCtx(a, "main-wait-none"), "agent_wait", `{"agent":"查无此人","timeout_sec":5}`); err == nil {
		t.Fatal("指向不存在的 agent 应报错")
	}
	_ = agent.HostKey // 保持 agent 包引用(宿主上下文在本文件其余用例里用到)
}
