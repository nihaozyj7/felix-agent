package main

import (
	"fmt"
	"strings"
	"time"

	"felix/agent"
)

/* ---------------- 信箱:投递、即时送达、已读与未读 ---------------- */

// deliverLocked 把一条消息投进信箱(调用方已持锁)。目标不存在时静默丢弃
// (调用方负责先校验目标),超出保留条数时丢最旧的。
func (m *collabManager) deliverLocked(mainConv string, st *collabState, msg collabMsg) collabMsg {
	if msg.ID == "" {
		st.Seq++
		msg.ID = fmt.Sprintf("m%d", st.Seq)
	}
	msg.At = time.Now().UnixMilli()
	st.Mail = append(st.Mail, msg)
	if len(st.Mail) > collabMsgKeep {
		st.Mail = st.Mail[len(st.Mail)-collabMsgKeep:]
	}
	// 往来消息也进过程日志:面板「过程」页能一路看下来(用户要的是不黑箱)
	if ag := findCollabAgent(st, msg.To); ag != nil {
		who := "主对话"
		if msg.From != collabMain {
			if f := findCollabAgent(st, msg.From); f != nil {
				who = f.Name
			}
		}
		appendLogLocked(ag, collabLogMsg, "收到「"+who+"」的消息("+collabKindText(msg.Kind)+"):"+collabClip(msg.Text, 120))
	}
	// 有信就是有新事件:让 agent_wait 的等待者立刻醒来判定
	m.signalWaitersLocked()
	if m.logHook != nil {
		m.logHook(mainConv, CollabEvent{ConvId: mainConv, Kind: "message", AgentId: msg.To, Text: msg.Text, From: msg.From, MsgKind: msg.Kind})
	}
	return msg
}

// send 投递一条消息并落盘;目标是 main 时校验主对话存在,是 agent 时校验它还在。
//
// 投递后立即尝试「即时送达」:收件方正在跑时经引擎的引导机制把这条消息插进它
// 下一次模型请求(用户要的是异步信箱,但信箱不等于「等它跑完才看到」)。
// 送达成功即标记已读,未送达(对方没在跑)就留在信箱里等下次运行。
func (m *collabManager) send(mainConv, from, to, kind, text string) (collabMsg, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return collabMsg{}, fmt.Errorf("消息内容不能为空")
	}
	m.mu.Lock()
	st := m.load(mainConv)
	if to != collabMain {
		ag := findCollabAgent(st, to)
		if ag == nil {
			m.mu.Unlock()
			return collabMsg{}, fmt.Errorf("没有名为 %s 的协同 agent(用 agent_inbox 看当前有谁)", to)
		}
		if ag.Status == collabStatusStopped {
			m.mu.Unlock()
			return collabMsg{}, fmt.Errorf("协同 agent %s 已被销毁,无法再收消息", ag.Name)
		}
		if ag.Status == collabStatusDone {
			m.mu.Unlock()
			return collabMsg{}, fmt.Errorf("协同 agent %s 已上报完成,不能再收消息(确实还要它做事就重新派一个)", ag.Name)
		}
	}
	msg := m.deliverLocked(mainConv, st, collabMsg{From: from, To: to, Kind: kind, Text: text})
	m.saveLocked(mainConv, st)
	inject := m.injectHook
	m.mu.Unlock()

	if inject != nil {
		convId := to
		if to == collabMain {
			convId = mainConv
		}
		if inject(convId, collabIncomingText(m, mainConv, msg)) {
			m.markRead(mainConv, msg.ID)
		}
	}
	return msg, nil
}

// markGuidanceUndelivered 把「已标已读、却随终态事件 LostGuidance 退回」的引导
// 消息重新标为未读:它们没能进入模型,不重新排回信箱就会永久丢失。
// 返回重新标未读的条数。匹配按 send 注入时使用的同一渲染文本(collabIncomingText)。
func (m *collabManager) markGuidanceUndelivered(mainConv, to string, texts []string) int {
	if len(texts) == 0 {
		return 0
	}
	// 先拷出候选(不在持锁时调 collabIncomingText:它会经 nameOf 再取锁)
	m.mu.Lock()
	st := m.load(mainConv)
	cands := make([]collabMsg, 0, len(texts)+2)
	for _, msg := range st.Mail {
		if msg.To == to && msg.Read {
			cands = append(cands, msg)
		}
	}
	m.mu.Unlock()
	want := make(map[string]int, len(texts))
	for _, t := range texts {
		want[t]++
	}
	mark := make(map[string]bool)
	// 从最新往回找:同样文字的旧消息可能早已被消费过,要退的是最近被注入的那条
	for i := len(cands) - 1; i >= 0; i-- {
		c := cands[i]
		txt := collabIncomingText(m, mainConv, c)
		if want[txt] > 0 {
			want[txt]--
			mark[c.ID] = true
		}
	}
	if len(mark) == 0 {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st = m.load(mainConv)
	n := 0
	for i := range st.Mail {
		if mark[st.Mail[i].ID] && st.Mail[i].Read {
			st.Mail[i].Read = false
			n++
		}
	}
	if n > 0 {
		m.saveLocked(mainConv, st)
		m.signalWaitersLocked()
	}
	return n
}

// markRead 把一条消息标记为已读(按 id)。
func (m *collabManager) markRead(mainConv, msgId string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	for i := range st.Mail {
		if st.Mail[i].ID == msgId {
			if st.Mail[i].Read {
				return
			}
			st.Mail[i].Read = true
			m.saveLocked(mainConv, st)
			return
		}
	}
}

// collabIncomingText 渲染「即时送达」给收件人看的那条消息。
// 收件人是协同 agent 时带上来信者(主对话 / 兄弟),是主对话时统一标成协同来信。
func collabIncomingText(m *collabManager, mainConv string, msg collabMsg) string {
	who := m.nameOf(mainConv, msg.From)
	if msg.To == collabMain {
		return "【协同来信 · " + who + "】\n" + msg.Text
	}
	switch msg.Kind {
	case collabKindGuide:
		return "【主对话的引导】\n" + msg.Text
	case collabKindAnswer:
		return "【主对话对你问题的回复】\n" + msg.Text
	}
	return "【来自 " + who + " 的消息】\n" + msg.Text
}

// unreadFor 取某个收件人(to)的未读消息并标记已读(取走即销账,不会重复注入)。
func (m *collabManager) unreadFor(mainConv, to string) []collabMsg {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	var out []collabMsg
	changed := false
	for i := range st.Mail {
		msg := &st.Mail[i]
		if msg.To == to && !msg.Read {
			msg.Read = true
			out = append(out, *msg)
			changed = true
		}
	}
	if changed {
		m.saveLocked(mainConv, st)
	}
	return out
}

// hasUnread 判断某个收件人是否还有未读消息(不取走)。
func (m *collabManager) hasUnread(mainConv, to string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	for _, msg := range st.Mail {
		if msg.To == to && !msg.Read {
			return true
		}
	}
	return false
}

/* ---------------- 主对话历史镜像 ---------------- */

// snapshotMainHistory 记录主对话最近一次请求的消息历史与用户原话。
// 协同 agent 的 agent_transcript 读「主 agent 最近 N 条消息」就从这里取。
func (m *collabManager) snapshotMainHistory(mainConv, prompt string, history []agent.ChatMsg) {
	if strings.TrimSpace(mainConv) == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mainHistory[mainConv] = append([]agent.ChatMsg(nil), history...)
	m.mainPrompt[mainConv] = prompt
}
