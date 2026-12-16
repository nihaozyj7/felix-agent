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

// markCollabRunning 把某个 agent 标成「正在跑」:等待只有在目标真的在跑时才该挂住,
// 停在 idle 的目标按语义必须立刻返回(见 collabStalled)。
func markCollabRunning(t *testing.T, m *collabManager, conv, ref string) collabAgentView {
	t.Helper()
	v, ok := m.get(conv, ref)
	if !ok {
		t.Fatalf("没有名为 %s 的协同 agent", ref)
	}
	m.beginRun(conv, v.ID)
	m.setStatus(conv, v.ID, collabStatusRunning, "开始分析")
	return v
}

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

// 目标在「开始等待之前」就已经收工:这不是新事件,不能命中。
// （旧实现把「此刻是否终结」直接当事件,于是每次等待都在 0.0s 返回同一条「已结束」,
// 模型以为有进展、反复再等 —— 真实对话里这样空转了 35 次。）
func TestAgentWaitAlreadyDoneIsNotAnEvent(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-done"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	m := a.CollabManager()
	v, _ := m.get(conv, "写手")
	m.setStatus(conv, v.ID, collabStatusDone, "已上报完成")

	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"done","timeout_sec":5}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("目标已终结时应立刻返回,实际等了 %v", el)
	}
	if strings.Contains(out, "等到了") {
		t.Fatalf("收工发生在等待开始之前,不该算等到: %s", out)
	}
	// 必须指明「去别处取结论」,否则模型只会再等一遍
	if !strings.Contains(out, "已经结束") || !strings.Contains(out, "agent_transcript") {
		t.Fatalf("应说明这些目标不会再产生事件、改读 transcript: %s", out)
	}
	// event 写 any 也一样:早结束的目标不该把等待抢答掉
	out2, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"any","timeout_sec":0}`)
	if err != nil {
		t.Fatalf("agent_wait(any): %v", err)
	}
	if strings.Contains(out2, "等到了") {
		t.Fatalf("any 也不该被早结束的目标抢答: %s", out2)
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
	v := markCollabRunning(t, m, conv, "写手")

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

// 目标停在 idle(本轮收尾、没上报)时不该空等到超时:它不会自己再动。
// 旧实现把 idle 当「还在推进」,于是等满 timeout(默认 120s、上限 900s),醒来还被
// 建议「可以再等一次」—— 用户报的「主对话永远卡在等待里」有一半是这条。
func TestAgentWaitIdleTargetReturnsPromptly(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-timeout"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	// 直接造成「本轮已收尾、没上报」的待命态(测试环境里 spawn 会因缺密钥落 error)
	m := a.CollabManager()
	v, _ := m.get(conv, "写手")
	m.setStatus(conv, v.ID, collabStatusIdle, "本轮结束,等待新消息")
	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"*","event":"done","timeout_sec":10}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("目标已停下(待命)时应立刻返回,实际等了 %v", el)
	}
	if strings.Contains(out, "等到了") {
		t.Fatalf("没有事件时不该报告等到: %s", out)
	}
	// 等待只负责解除阻塞,不投递目标现状清单(会撑爆上下文)
	if strings.Contains(out, "它们现在的状态") || strings.Contains(out, "工具 ") || strings.Contains(out, "↑") {
		t.Fatalf("等待结果不该附带目标现状清单: %s", out)
	}
	if strings.Contains(out, "还在推进") {
		t.Fatalf("待命不是「还在推进」,不该建议再等一次: %s", out)
	}
	// 必须点明它停下了、并给出下一步(agent_retry / agent_transcript)
	if !strings.Contains(out, "已经停下") || !strings.Contains(out, "agent_retry") ||
		!strings.Contains(out, "agent_transcript") {
		t.Fatalf("应说明目标已停下并给出下一步: %s", out)
	}
}

// 目标运行失败(error)时等待必须立刻返回并把失败原因报出来,由主 agent 决定下一步
// —— 不能让它以为「对方还在跑」继续等下去(用户明确要求的行为)。
func TestAgentWaitFailsFastOnError(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-fail"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	m := a.CollabManager()
	v := markCollabRunning(t, m, conv, "写手")
	go func() {
		time.Sleep(120 * time.Millisecond)
		m.setStatus(conv, v.ID, collabStatusError, "运行失败:模型调用失败:502 Bad Gateway")
	}()

	start := time.Now()
	// event 写 report(失败时它不会有上报):等待也必须立刻结束,而不是等满上限
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"report","timeout_sec":10}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("目标失败后应立刻返回,实际等了 %v", el)
	}
	if !strings.Contains(out, "运行失败") || !strings.Contains(out, "502") {
		t.Fatalf("应报出失败原因: %s", out)
	}
	if !strings.Contains(out, "agent_retry") {
		t.Fatalf("应给出下一步选项(agent_retry 继续 / 重派 / 自己干): %s", out)
	}
	if strings.Contains(out, "还在推进") {
		t.Fatalf("失败的目标不在推进,不该建议再等一次: %s", out)
	}
}

// event=done 要把「出错」也算收工,并且立刻命中。
func TestAgentWaitDoneHitsOnError(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-done-err"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	m := a.CollabManager()
	v := markCollabRunning(t, m, conv, "写手")
	go func() {
		time.Sleep(120 * time.Millisecond)
		m.setStatus(conv, v.ID, collabStatusError, "运行失败:上游 502")
	}()
	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"done","timeout_sec":10}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("失败即收工,应立刻返回,实际等了 %v", el)
	}
	if !strings.Contains(out, "等到了") || !strings.Contains(out, "已结束(出错)") {
		t.Fatalf("event=done 应把出错算作收工: %s", out)
	}
}

// 「终结 → 被 retry 复活 → 再次终结」:done 仍然要命中。
// 旧实现拿「基线是否终结」比状态字符串,这条路径上 done 永久不命中 ——
// 主对话于是等满上限、再等还是等不到(用户报的「永远阻塞」另一半就是它)。
func TestAgentWaitDoneAfterRetry(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-revive"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	m := a.CollabManager()
	v := markCollabRunning(t, m, conv, "写手")
	// 等待期间:失败 → 被唤起再跑 → 又失败(EndSeq 0 → 1 → 2)
	go func() {
		time.Sleep(100 * time.Millisecond)
		m.setStatus(conv, v.ID, collabStatusError, "运行失败:上游 502")
		time.Sleep(60 * time.Millisecond)
		markCollabRunning(t, m, conv, v.ID)
		time.Sleep(60 * time.Millisecond)
		m.setStatus(conv, v.ID, collabStatusError, "运行失败:上游 502(再次)")
	}()
	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"done","timeout_sec":8}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("复活后又收工,应立刻返回,实际等了 %v", el)
	}
	if !strings.Contains(out, "等到了") || !strings.Contains(out, "已结束(出错)") {
		t.Fatalf("复活后的收工必须算事件: %s", out)
	}
}

// 多目标里一个失败、另一个还在跑:失败要立刻打断等待(不能让主对话被另一个目标的
// 进度拖着继续堵着,等满才发现有个已经死了)。还没收工的那个仍在结果里说明「在跑」。
func TestAgentWaitFailInterruptsEvenIfOtherRunning(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-mixed"
	ctx := collabToolCtx(a, conv)
	for _, n := range []string{"甲", "乙"} {
		if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"`+n+`","task":"干活"}`); err != nil {
			t.Fatalf("agent_spawn %s: %v", n, err)
		}
	}
	m := a.CollabManager()
	m.setStatus(conv, markCollabRunning(t, m, conv, "甲").ID, collabStatusRunning, "开始分析")
	m.setStatus(conv, markCollabRunning(t, m, conv, "乙").ID, collabStatusRunning, "开始分析")
	first, _ := m.get(conv, "甲")
	go func() {
		time.Sleep(120 * time.Millisecond)
		m.setStatus(conv, first.ID, collabStatusError, "运行失败:上游 502")
	}()
	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agents":["甲","乙"],"event":"report","timeout_sec":10}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("有目标失败时应立刻返回,实际等了 %v", el)
	}
	if !strings.Contains(out, "等待被中断") || !strings.Contains(out, "502") {
		t.Fatalf("应报出失败: %s", out)
	}
	if !strings.Contains(out, "还有目标在跑") {
		t.Fatalf("应说明另一个还在跑、处理完失败再回来等: %s", out)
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
	markCollabRunning(t, a.CollabManager(), conv, "写手")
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
	markCollabRunning(t, a.CollabManager(), conv, "写手")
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
	markCollabRunning(t, m, conv, "甲")
	markCollabRunning(t, m, conv, "乙")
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

// agents 列表(数组)+ 早结束的目标不抢答:甲在等待之前就收工了,乙还在跑 ——
// 等 done 必须一直等到乙收工,而不是立刻拿甲交差。
func TestAgentWaitAgentsListSkipsEnded(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-list"
	ctx := collabToolCtx(a, conv)
	for _, n := range []string{"甲", "乙"} {
		if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"`+n+`","task":"干活"}`); err != nil {
			t.Fatalf("agent_spawn %s: %v", n, err)
		}
	}
	m := a.CollabManager()
	first, _ := m.get(conv, "甲")
	second, _ := m.get(conv, "乙")
	// 甲先收工(在等待开始之前),乙还在跑
	m.setStatus(conv, first.ID, collabStatusDone, "已完成")
	markCollabRunning(t, m, conv, "乙")
	go func() {
		time.Sleep(200 * time.Millisecond)
		m.setStatus(conv, second.ID, collabStatusDone, "已完成")
	}()

	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agents":["甲","乙"],"event":"done","timeout_sec":8}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el < 150*time.Millisecond {
		t.Fatalf("不该被早已收工的「甲」抢答,实际只等了 %v", el)
	}
	if !strings.Contains(out, "「乙」") {
		t.Fatalf("应报告是「乙」命中了条件: %s", out)
	}
	if !strings.Contains(out, "开始等待之前就已经结束") || !strings.Contains(out, "agent_transcript") {
		t.Fatalf("应提示「甲」早结束、改读 transcript: %s", out)
	}
}

// agents 传单个元素 = 等单个目标(与 agent 写一个名字等价)。
func TestAgentWaitSingleInList(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-single"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	m := a.CollabManager()
	v := markCollabRunning(t, m, conv, "写手")
	go func() {
		time.Sleep(120 * time.Millisecond)
		_, _ = m.send(conv, v.ID, collabMain, collabKindReport, "写完了")
	}()
	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agents":["写手"],"event":"report","timeout_sec":8}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("上报后应立刻唤醒,实际等了 %v", el)
	}
	if !strings.Contains(out, "等到了") || !strings.Contains(out, "写完了") {
		t.Fatalf("等待结果异常: %s", out)
	}
}

// timeout_sec 传 0 = 只查一次(与 -1 同义;schema 一直这么写,实现曾经当成默认 120s)。
func TestAgentWaitZeroMeansOnce(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-zero"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"done","timeout_sec":0}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("timeout_sec=0 应立即返回,实际等了 %v", el)
	}
	if !strings.Contains(out, "只查一次") {
		t.Fatalf("应说明这是只查一次: %s", out)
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

// 启动失败(这里走「未配置 API 密钥」)也必须让 agent 落到 error 并带着原因返回:
// 从前它停在 idle(待命),主对话等待时看不到任何失败信号,只能等满上限。
func TestAgentWaitStartFailureReportsError(t *testing.T) {
	a := newCollabTestApp(t)
	conv := "main-wait-startfail"
	ctx := collabToolCtx(a, conv)
	if _, err := callCollabTool(t, ctx, "agent_spawn", `{"name":"写手","task":"写三章"}`); err != nil {
		t.Fatalf("agent_spawn: %v", err)
	}
	m := a.CollabManager()
	v, _ := m.get(conv, "写手")
	if _, err := a.collabStart(conv, v.ID); err == nil {
		t.Fatal("未配置密钥时启动应报错")
	}
	got, _ := m.get(conv, "写手")
	if got.Status != collabStatusError {
		t.Fatalf("启动失败应落 error 状态,得到 %q", got.Status)
	}
	start := time.Now()
	out, err := callCollabTool(t, ctx, "agent_wait", `{"agent":"写手","event":"report","timeout_sec":10}`)
	if err != nil {
		t.Fatalf("agent_wait: %v", err)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("目标启动失败应立刻返回,实际等了 %v", el)
	}
	if !strings.Contains(out, "运行失败") || !strings.Contains(out, "密钥") {
		t.Fatalf("应报出启动失败原因: %s", out)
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
