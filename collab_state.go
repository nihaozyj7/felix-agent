package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"felix/agent"
)

/* ---------------- 落盘与状态:collab.json、运行态、运行权抢占 ---------------- */

/* ---------------- 落盘 ---------------- */

// collabRootDir 返回某个主对话的协同数据目录 %AppData%\Felix\collab\<主对话id>。
func collabRootDir(mainConv string) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "collab", safeConvID(mainConv))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// collabStateFile 返回状态文件路径。
func collabStateFile(mainConv string) (string, error) {
	dir, err := collabRootDir(mainConv)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "collab.json"), nil
}

// load 读盘(内存里没有该主对话的状态时)。读到的运行态一律回退为已结束:
// 进程重启后不存在任何还在跑的协同 agent,留在 running/idle 会让面板永远转圈。
func (m *collabManager) load(mainConv string) *collabState {
	if st, ok := m.states[mainConv]; ok {
		return st
	}
	st := &collabState{}
	if path, err := collabStateFile(mainConv); err == nil {
		if data, rerr := os.ReadFile(path); rerr == nil {
			_ = json.Unmarshal(data, st)
		}
	}
	for _, ag := range st.Agents {
		switch ag.Status {
		case collabStatusRunning, collabStatusIdle:
			ag.Status = collabStatusStopped
			ag.LastLine = "应用重启,协同 agent 已结束"
		}
		ag.cancel = nil
		ag.requestId = ""
		// 内存映射要在读盘后补上:面板里的历史 agent 仍要能解析它的转录
		collabOwners.Store(ag.ID, mainConv)
	}
	m.states[mainConv] = st
	return st
}

// saveLocked 落盘(调用方已持锁)。写失败只影响重启后的历史展示,不影响当前运行。
func (m *collabManager) saveLocked(mainConv string, st *collabState) {
	path, err := collabStateFile(mainConv)
	if err != nil {
		return
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	_ = atomicWriteFile(path, data, 0o644)
}

// setStatus 更新状态/活动行(运行过程中由事件驱动)。
func (m *collabManager) setStatus(mainConv, agentId, status, lastLine string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, agentId)
	if ag == nil {
		return false
	}
	prev := ag.Status
	// stopped 是终态:后台收尾/重试等迟到的写入不能把已销毁的 agent 改回活跃态
	if prev == collabStatusStopped && status != collabStatusStopped {
		return false
	}
	// done 也是终态:模型已上报完成,收尾不能把它覆盖成 idle/error
	if prev == collabStatusDone && status != collabStatusDone {
		return false
	}
	ag.Status = status
	if collabTerminal(status) && !collabTerminal(prev) {
		ag.EndSeq++
	}
	if lastLine != "" {
		ag.LastLine = lastLine
	}
	ag.UpdatedAt = time.Now().UnixMilli()
	m.saveLocked(mainConv, st)
	m.signalWaitersLocked()
	return true
}

// collabRunClaim 「检查状态 → 抢运行权 → 取走未读来信」这一原子步骤的结果。
type collabRunClaim int

const (
	// collabClaimOK 抢到了:可以开跑(运行权已落,返回的来信已标已读)。
	collabClaimOK collabRunClaim = iota
	// collabClaimRunning 已在跑:不重复启动,来信由正在跑的那一轮负责。
	collabClaimRunning
	// collabClaimNoContent 没未读来信、历史也已完整:这次没有任何可跑的内容。
	collabClaimNoContent
	// collabClaimStopped 已被销毁。
	collabClaimStopped
	// collabClaimDone 已上报完成。
	collabClaimDone
	// collabClaimMissing 没有这个协同 agent。
	collabClaimMissing
)

// claimRunWithInbox 原子地完成三件事:检查状态 → 抢运行权(置 running) →
// 取走未读来信(标已读)并落盘。
//
// 这三步必须在同一把锁里:从前 collabStart 先 unreadFor(把来信标已读并落盘)、
// 后 beginRunGuarded 抢运行权,并发唤醒(用户连点 agent_send、上一轮收尾再唤醒、
// 工具层 start)时输掉竞争的那一次已经把来信销账,内容却既没进 Turns 也没进
// 模型输入 —— 静默丢信。现在只有确认能跑之后才销账,且销账与置 running 是同一次落盘。
//
// 返回 collabClaimNoContent 表示「没内容可跑」:此时既没抢运行权也没动信箱
// (未读条数为 0,本就没标过任何已读),调用方按原语义返回 (false, nil)。
func (m *collabManager) claimRunWithInbox(mainConv, agentId, lastLine string) ([]collabMsg, collabRunClaim) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, agentId)
	if ag == nil {
		return nil, collabClaimMissing
	}
	switch ag.Status {
	case collabStatusStopped:
		return nil, collabClaimStopped
	case collabStatusDone:
		return nil, collabClaimDone
	case collabStatusRunning:
		return nil, collabClaimRunning
	}
	// 未读来信先在内存里取出来;只有确认能跑下去才会随运行权一起落盘
	var msgs []collabMsg
	for i := range st.Mail {
		msg := &st.Mail[i]
		if msg.To == agentId && !msg.Read {
			msg.Read = true
			msgs = append(msgs, *msg)
		}
	}
	// 没有来信、历史也已完整(至少跑过一轮)→ 这次没内容可做:
	// 不置 running、不落盘,免得把状态改成运行中再回滚
	if len(msgs) == 0 && len(ag.Turns) > 0 {
		return nil, collabClaimNoContent
	}
	now := time.Now()
	ag.runStart = now.UnixMilli()
	ag.liveText = ""
	ag.RecentTools = nil
	ag.Status = collabStatusRunning
	if lastLine != "" {
		ag.LastLine = lastLine
	}
	ag.UpdatedAt = now.UnixMilli()
	m.saveLocked(mainConv, st)
	m.signalWaitersLocked()
	return msgs, collabClaimOK
}

// releaseRunClaim 撤销一次「抢到了但没跑起来」的运行权:先按收尾路径清掉运行态
// (endRun),再把状态与活动行还原成抢占前的样子。
//
// 只有「抢到运行权却没有可用的输入」这一种情形会用到(正常路径在锁内就已判定
// 没内容可跑、直接不抢),留着是为了让那条兜底不至于把 agent 卡在 running 上。
func (m *collabManager) releaseRunClaim(mainConv, agentId, prevStatus, prevLine string) {
	m.endRun(mainConv, agentId, "")
	if strings.TrimSpace(prevStatus) == "" {
		prevStatus = collabStatusIdle
	}
	m.setStatus(mainConv, agentId, prevStatus, prevLine)
}

// noteActivity 只更新活动行(不落盘:日志行更新频繁,落盘交给状态变更)。
func (m *collabManager) noteActivity(mainConv, agentId, line string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, agentId)
	if ag == nil {
		return
	}
	if line != "" {
		ag.LastLine = line
	}
	ag.UpdatedAt = time.Now().UnixMilli()
}

// addTurn 追加一段纯文本历史(续跑时回填给模型)。
func (m *collabManager) addTurn(mainConv, agentId, role, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, agentId)
	if ag == nil {
		return
	}
	ag.Turns = append(ag.Turns, collabTurn{Role: role, Text: text})
	if len(ag.Turns) > collabTurnKeep {
		ag.Turns = ag.Turns[len(ag.Turns)-collabTurnKeep:]
	}
	m.saveLocked(mainConv, st)
}

// addUsage 累计一次模型调用的用量。
func (m *collabManager) addUsage(mainConv, agentId string, u *agent.Usage) {
	if u == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, agentId)
	if ag == nil {
		return
	}
	ag.Usage.add(u)
	st.UsageTotal.add(u)
}

// usageTotal 返回该主对话全部协同 agent 的累计用量(含已销毁的;状态栏合并统计用)。
func (m *collabManager) usageTotal(mainConv string) collabUsage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.load(mainConv).UsageTotal
}

// noteToolCall 记一次工具调用(面板显示「它调了几次工具」与最近用了哪些工具)。
// 同一次调用会被引擎上报多次(流里先报工具名、执行前补参数),去重由调用方按 callId 做。
func (m *collabManager) noteToolCall(mainConv, agentId, tool string) {
	tool = strings.TrimSpace(tool)
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	if ag := findCollabAgent(st, agentId); ag != nil {
		ag.ToolCalls++
		if tool != "" {
			ag.RecentTools = append(ag.RecentTools, tool)
			if n := len(ag.RecentTools); n > collabRecentToolsKeep {
				ag.RecentTools = ag.RecentTools[n-collabRecentToolsKeep:]
			}
		}
	}
}

// setModelName 记录最近一轮用的模型。
func (m *collabManager) setModelName(mainConv, agentId, model string) {
	if strings.TrimSpace(model) == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	if ag := findCollabAgent(st, agentId); ag != nil {
		ag.Model = strings.TrimSpace(model)
	}
}

// beginRun 标记本轮开始(面板据此实时显示「已跑 Ns」),并清掉上一轮的正文尾部。
func (m *collabManager) beginRun(mainConv, agentId string) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, agentId)
	if ag == nil {
		return
	}
	ag.runStart = now.UnixMilli()
	ag.liveText = ""
	// 工具行说的是「这一轮在用什么工具」,新一轮开始就清空(累计次数另算)
	ag.RecentTools = nil
	ag.UpdatedAt = now.UnixMilli()
}

// setLive 更新「正在生成的正文尾部」(面板显示它此刻在写什么)。
// 传进来的已是截好的尾部;非运行中收到的落后事件直接忽略。
func (m *collabManager) setLive(mainConv, agentId, text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	if ag := findCollabAgent(st, agentId); ag != nil {
		ag.liveText = text
	}
}

// endRun 收尾本轮:累加耗时、记住正文、清掉运行态(面板不再显示「已跑 Ns」)。
func (m *collabManager) endRun(mainConv, agentId, reply string) int64 {
	now := time.Now().UnixMilli()
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, agentId)
	if ag == nil {
		return 0
	}
	var elapsed int64
	if ag.runStart > 0 {
		elapsed = now - ag.runStart
		if elapsed > 0 {
			ag.ElapsedMs += elapsed
		}
	}
	ag.runStart = 0
	ag.liveText = ""
	ag.UpdatedAt = now
	if r := strings.TrimSpace(reply); r != "" {
		ag.LastReply = r
	}
	m.signalWaitersLocked()
	return elapsed
}

// addRound 记一轮已跑过的对话。
func (m *collabManager) addRound(mainConv, agentId string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	if ag := findCollabAgent(st, agentId); ag != nil {
		ag.Rounds++
		m.signalWaitersLocked()
	}
}

// bindRun 登记正在跑的取消函数与请求 id(空串/空函数 = 清除)。
func (m *collabManager) bindRun(mainConv, agentId, requestId string, cancel func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, agentId)
	if ag == nil {
		return
	}
	ag.requestId = requestId
	ag.cancel = cancel
}
