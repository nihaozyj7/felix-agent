package main

import (
	"fmt"
	"strings"
	"time"
)

/* ---------------- 生命周期:派单、重试、销毁 ---------------- */

/* ---------------- 生命周期 ---------------- */

// spawn 新建一个协同 agent 并把首条任务投进它的信箱。
// 返回 agent 的只读视图;调用方随后负责启动它的运行(见 collab_run.go)。
func (m *collabManager) spawn(mainConv, name, task string) (collabAgentView, error) {
	mainConv = strings.TrimSpace(mainConv)
	task = strings.TrimSpace(task)
	if mainConv == "" {
		return collabAgentView{}, fmt.Errorf("缺少对话 id")
	}
	if task == "" {
		return collabAgentView{}, fmt.Errorf("task 不能为空:请把要它独立完成的事情写清楚")
	}
	if name = strings.TrimSpace(name); name == "" {
		name = "协同"
	}
	// 上限从设置实时读取(在读锁外取,避免持 m.mu 时读盘/解析设置)。
	maxAgents := m.maxAgentsLimit()
	if maxAgents <= 0 {
		return collabAgentView{}, fmt.Errorf("协同 agent 功能已关闭:当前用户最大允许 0 个协同 agent;请不要再重复尝试派单,由你直接完成任务")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	if n := collabLiveCount(st); n >= maxAgents {
		return collabAgentView{}, fmt.Errorf("已达到数量上限:当前用户最大允许 %d 个协同 agent,现有 %d 个未销毁且未完成(含出错待重试的);请不要再重复尝试派单,先完成手头工作,或在确实需要时用 agent_stop 销毁不用的 agent", maxAgents, n)
	}
	now := time.Now()
	st.Seq++
	ag := &collabAgent{
		ID:        fmt.Sprintf("%s%d", collabAgentPrefix, now.UnixNano()),
		Name:      uniqueCollabName(st, name),
		Task:      task,
		MainConv:  mainConv,
		Status:    collabStatusIdle,
		CreatedAt: now.UnixMilli(),
		UpdatedAt: now.UnixMilli(),
		LastLine:  "已派出,等待开跑",
	}
	st.Agents = append(st.Agents, ag)
	appendLogLocked(ag, collabLogStart, "已派出,等待开跑")
	collabOwners.Store(ag.ID, mainConv)
	m.deliverLocked(mainConv, st, collabMsg{From: collabMain, To: ag.ID, Kind: collabKindTask, Text: task})
	m.saveLocked(mainConv, st)
	return ag.view(), nil
}

// uniqueCollabName 让同主对话内的 agent 名唯一(重名追加序号),否则工具按名字找不到人。
func uniqueCollabName(st *collabState, name string) string {
	used := map[string]bool{}
	for _, ag := range st.Agents {
		used[ag.Name] = true
	}
	if !used[name] {
		return name
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", name, i)
		if !used[cand] {
			return cand
		}
	}
}

// collabLiveCount 统计占名额的 agent 数:未销毁且未完成。
// 出错但可重试(error)也占名额——它仍是「同一份上下文还活着」,重试会重新跑起来;
// 只有 stopped/done 释放名额。
func collabLiveCount(st *collabState) int {
	n := 0
	for _, ag := range st.Agents {
		if ag.Status != collabStatusStopped && ag.Status != collabStatusDone {
			n++
		}
	}
	return n
}

// retry 让一个已经停下的协同 agent 从上次中断处继续:往它信箱里投一条引导,
// 由调用方随后唤起它(collabStart)。
//
// 为什么要有它:协同 agent 跑一轮失败(error)或半途收工(idle)时,主对话以前只能
// agent_stop 再 agent_spawn —— 那等于把它的上下文与已完成的产出全丢掉重来,既贵
// 又容易把工作区搞成两套半成品。重试保留历史,只补一句「接着干」。
func (m *collabManager) retry(mainConv, ref string) (collabMsg, error) {
	m.mu.Lock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, ref)
	if ag == nil {
		m.mu.Unlock()
		return collabMsg{}, fmt.Errorf("没有名为 %s 的协同 agent", ref)
	}
	name, status, lastLine, id := ag.Name, ag.Status, ag.LastLine, ag.ID
	if status == collabStatusStopped {
		m.mu.Unlock()
		return collabMsg{}, fmt.Errorf("协同 agent %s 已被销毁,不能重试(确实还要做就重新派一个)", name)
	}
	if status == collabStatusDone {
		m.mu.Unlock()
		return collabMsg{}, fmt.Errorf("协同 agent %s 已上报完成,不能重试(确实还要做就重新派一个)", name)
	}
	if status == collabStatusRunning {
		m.mu.Unlock()
		return collabMsg{}, fmt.Errorf("协同 agent %s 正在运行,不用重试(要改方向用 agent_send)", name)
	}
	m.mu.Unlock()
	return m.send(mainConv, collabMain, id, collabKindGuide, collabRetryGuide(status, lastLine))
}

// collabRetryGuide 生成「接着干」的引导文本。失败过的要把失败原因告诉它并强调
// 「不要从头重做」——它是同一段上下文里的同一个人,不是新派来的。
func collabRetryGuide(status, lastLine string) string {
	if status == collabStatusError {
		return "上一轮运行没有跑完(" + collabClip(lastLine, 160) + ")。请从中断处继续把任务做完:" +
			"先看已有历史与工作区现状,不要从头重做,已经产出/改好的东西不要再来一遍;做完后用 agent_report(done=true) 上报。"
	}
	return "请继续推进任务:把还没做完的部分做完,做完后用 agent_report(done=true) 上报,并写清产出位置与遗留问题。"
}

// stop 销毁一个协同 agent:取消正在跑的循环并标记结束。
func (m *collabManager) stop(mainConv, agentId, reason string) bool {
	m.mu.Lock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, agentId)
	if ag == nil {
		m.mu.Unlock()
		return false
	}
	cancel := ag.cancel
	ag.cancel = nil
	now := time.Now().UnixMilli()
	// 收尾运行态:销毁后不该再显示「已跑 Ns」或留着半截正文尾部
	if ag.runStart > 0 {
		if el := now - ag.runStart; el > 0 {
			ag.ElapsedMs += el
		}
		ag.runStart = 0
	}
	ag.liveText = ""
	if !collabTerminal(ag.Status) {
		// 销毁也是一次终结:agent_wait 等 done 时要能靠 EndSeq 命中(见 collabAgent.EndSeq)
		ag.EndSeq++
	}
	ag.Status = collabStatusStopped
	ag.LastLine = firstNonEmpty(reason, "已销毁")
	ag.UpdatedAt = now
	appendLogLocked(ag, collabLogStatus, "已销毁:"+ag.LastLine)
	agentId, lastLine := ag.ID, ag.LastLine
	m.saveLocked(mainConv, st)
	// 状态变更同样算事件:等「它收工/出错」的 agent_wait 要立刻醒
	m.signalWaitersLocked()
	m.mu.Unlock()
	// 必须把状态变化推给前端:状态栏的协同入口按「是否还有未销毁的 agent」显隐,
	// 不推事件的话销毁后入口会一直挂着(徽标停在旧数字)。
	if m.logHook != nil {
		m.logHook(mainConv, CollabEvent{ConvId: mainConv, Kind: "status", AgentId: agentId,
			Status: collabStatusStopped, Text: lastLine})
	}
	if cancel != nil {
		cancel()
	}
	return true
}

// stopAll 销毁该对话下所有还没销毁的协同 agent,返回销毁数量。
//
// 删除对话时必须调它:从前前端只停主流 + 清队列、后端只删磁盘,而 cl-* 的循环
// 还在跑、还在往工作区写文件 —— 用户以为对话没了,后台却还在改他的项目。
func (m *collabManager) stopAll(mainConv, reason string) int {
	if m == nil || strings.TrimSpace(mainConv) == "" {
		return 0
	}
	m.mu.Lock()
	st := m.load(mainConv)
	ids := make([]string, 0, len(st.Agents))
	for _, ag := range st.Agents {
		if ag.Status != collabStatusStopped {
			ids = append(ids, ag.ID)
		}
	}
	m.mu.Unlock()
	n := 0
	for _, id := range ids {
		if m.stop(mainConv, id, reason) {
			n++
		}
	}
	return n
}
