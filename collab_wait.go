package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

/* ================= 等待协同 agent 的事件(agent_wait) =================
 *
 * 信箱本身是异步的:主对话派完单后若想知道「它干完了没、有没有事问我」,
 * 唯一的办法是反复调 agent_inbox 轮询 —— 每次轮询都要付一次模型请求的钱与时间,
 * 而大多数时候什么也没有。agent_wait 把这种轮询换成一个阻塞式等待:
 *
 *   - 由「状态/信箱变化」瞬间唤醒(见 collabManager.signalWaitersLocked),
 *     不是定时轮询,所以延迟只在毫秒级;
 *   - 等待期间不消耗任何 token;醒来时顺手把目标发来的未读信取走(省一次 agent_inbox);
 *   - 有明确上限(默认 120s,最多 900s),并尊重 ctx 取消(用户点「停止」立刻返回);
 *   - 目标已全部终结(完成/销毁/出错)时立刻返回「不会有新事件」,不空等到超时;
 *   - 等待状态写进 manager(CollabList 的 wait 字段),协同面板据此显示
 *     「主对话正在等待 写手 的上报:已等 12s」—— 主 agent 卡在这里,界面必须看得出来。
 *
 * 只有主对话能用(见 collab_run.go 的 collabMainOnlyTools):协同侧互相等待会形成
 * 死锁(A 等 B、B 等 A 谁都不动),协同之间的同步一律走异步信箱(agent_ask / agent_report)。
 */

// 等待的事件种类(工具参数 event 的取值)。
const (
	collabWaitAny     = "any"     // 以上任一(默认)
	collabWaitMessage = "message" // 目标发来了任何消息
	collabWaitReport  = "report"  // 目标上报了结论或提了问题
	collabWaitDone    = "done"    // 目标终结(完成/出错/被销毁)
	collabWaitRound   = "round"   // 目标跑完了一轮
	collabWaitStatus  = "status"  // 目标的状态或轮次发生了变化
)

// 等待时长(秒):默认给两分钟 —— 一次模型请求加若干工具调用大约就是这个量级;
// 上限十分钟,再长说明该去做别的事而不是在这里堵着。
const (
	collabWaitDefaultSec = 120
	collabWaitMaxSec     = 900
)

// collabWaitEventText 事件的可读词(工具返回与面板共用)。
func collabWaitEventText(ev string) string {
	switch ev {
	case collabWaitMessage:
		return "任何来信"
	case collabWaitReport:
		return "上报或提问"
	case collabWaitDone:
		return "收工(完成/出错/销毁)"
	case collabWaitRound:
		return "跑完一轮"
	case collabWaitStatus:
		return "状态变化"
	}
	return "任何进展"
}

// collabWaitEventOf 归一化单个 event 参数(未知值按 any 处理,不报错:模型写了个
// 近义词时应该降级等待而不是整轮失败)。
func collabWaitEventOf(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case collabWaitMessage, "mail", "来信":
		return collabWaitMessage
	case collabWaitReport, "上报":
		return collabWaitReport
	case collabWaitDone, "完成", "结束":
		return collabWaitDone
	case collabWaitRound, "轮次":
		return collabWaitRound
	case collabWaitStatus, "状态":
		return collabWaitStatus
	}
	return collabWaitAny
}

// collabWaitEventsOf 解析 event 参数:支持逗号分隔的多个事件(「等它的上报或者收工」
// 是很自然的诉求),空/未知一律退化成 any。
func collabWaitEventsOf(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ' ' || r == '|' || r == '/'
	}) {
		ev := collabWaitEventOf(part)
		if seen[ev] {
			continue
		}
		seen[ev] = true
		out = append(out, ev)
	}
	if len(out) == 0 {
		return []string{collabWaitAny}
	}
	// 含 any 就是「什么都算」,别的取值没有意义
	if seen[collabWaitAny] {
		return []string{collabWaitAny}
	}
	return out
}

// collabWaitEventsText 一组事件的可读词(工具返回与面板共用)。
func collabWaitEventsText(events []string) string {
	if len(events) == 0 {
		return collabWaitEventText(collabWaitAny)
	}
	parts := make([]string, 0, len(events))
	for _, ev := range events {
		parts = append(parts, collabWaitEventText(ev))
	}
	return strings.Join(parts, "或")
}

// collabWaitRefs 解析等待目标:agents 列表(首选)与 agent 字符串(兼容旧写法)合并,
// 各自都允许用逗号/顿号/空格分隔的多个名字。返回值空 = 任意协同 agent。
// 只等一个目标时,agents 传单元素列表、"agent" 写一个名字都行 —— 两者同义。
func collabWaitRefs(one string, many []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		for _, part := range strings.FieldsFunc(s, func(r rune) bool {
			return r == ',' || r == '，' || r == '、' || r == ';' || r == '；' ||
				r == ' ' || r == '\t' || r == '\n' || r == '|' || r == '/'
		}) {
			t := strings.TrimSpace(part)
			// 通配写法 = 不限定目标
			if t == "" || t == "*" || strings.EqualFold(t, "any") || t == "任意" {
				continue
			}
			k := strings.ToLower(t)
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, t)
		}
	}
	for _, s := range many {
		add(s)
	}
	add(one)
	return out
}

/* ---------------- 等待者注册表(信号机制) ---------------- */
// collabWaiter 一个等待者:channel 被关闭即唤醒(一次性,醒来后需重新注册)。
type collabWaiter struct{ ch chan struct{} }

// collabWaitState 主对话当前正在进行的等待(面板顶部据此显示一行)。
// 只存内存:进程重启后不存在任何等待。
type collabWaitState struct {
	Agents  []string `json:"agents"` // 目标的显示名(空 = 任意协同 agent)
	Event   string   `json:"event"`
	Summary string   `json:"summary"` // 人类可读:「等 写手 的上报」
	Since   int64    `json:"since"`   // 开始等待的时刻(面板算「已等 Ns」)
}

// signalWaitersLocked 唤醒所有等待者(调用方已持锁)。
// 关 channel 即唤醒:等待方醒来重新判定条件,不满足就再注册一个继续等。
func (m *collabManager) signalWaitersLocked() {
	for w := range m.waiters {
		close(w.ch)
		delete(m.waiters, w)
	}
}

// addWaiterLocked 注册一个等待者(调用方已持锁)。
func (m *collabManager) addWaiterLocked() *collabWaiter {
	w := &collabWaiter{ch: make(chan struct{})}
	if m.waiters == nil {
		m.waiters = map[*collabWaiter]struct{}{}
	}
	m.waiters[w] = struct{}{}
	return w
}

// dropWaiter 注销等待者(超时/取消离开时用;已被 signal 移除则空操作)。
func (m *collabManager) dropWaiter(w *collabWaiter) {
	if w == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.waiters[w]; ok {
		delete(m.waiters, w)
		close(w.ch)
	}
}

// setWait 登记「主对话正在等待」并推一条事件让面板立刻显示。
func (m *collabManager) setWait(mainConv string, st *collabWaitState) {
	m.mu.Lock()
	if m.waits == nil {
		m.waits = map[string]*collabWaitState{}
	}
	m.waits[mainConv] = st
	m.mu.Unlock()
	if m.logHook != nil {
		m.logHook(mainConv, CollabEvent{ConvId: mainConv, Kind: "wait", Text: st.Summary, Wait: st})
	}
}

// clearWait 清除等待标记(按 since 校验:两个等待不会互相清掉对方的状态)。
func (m *collabManager) clearWait(mainConv string, since int64) {
	m.mu.Lock()
	if cur, ok := m.waits[mainConv]; ok && (since == 0 || cur.Since == since) {
		delete(m.waits, mainConv)
	}
	m.mu.Unlock()
	if m.logHook != nil {
		m.logHook(mainConv, CollabEvent{ConvId: mainConv, Kind: "wait", Text: ""})
	}
}

// currentWait 读当前等待(面板快照用;没有则 nil)。
func (m *collabManager) currentWait(mainConv string) *collabWaitState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.waits[mainConv]
}

/* ---------------- 条件判定 ---------------- */

// collabWaitTarget 等待开始时某个目标的基线:判定「有没有发生新事情」的参照。
type collabWaitTarget struct {
	ID        string
	Name      string
	Status    string
	Rounds    int
	EndSeq    int   // 进入终结态的累计次数(见 collabAgent.EndSeq):done 事件靠它跨复活
	LastMsgAt int64 // 该 agent 发给主对话的消息里最新的时间戳(0 = 从没发过)
}

type collabWaitArgs struct {
	Refs    []string      // 目标引用(名字/ id);空 = 任意协同 agent
	Events  []string      // 等哪些事件(已归一化;含 any 表示什么都算)
	Timeout time.Duration // 最长等待时间
	Once    bool          // 只查一次立即返回(不等)
}

// waitBaselineLocked 解析目标并取基线(调用方已持锁)。
func (m *collabManager) waitBaselineLocked(mainConv string, refs []string) ([]collabWaitTarget, error) {
	st := m.load(mainConv)
	pick := func(ag *collabAgent) collabWaitTarget {
		return collabWaitTarget{
			ID: ag.ID, Name: ag.Name, Status: ag.Status, Rounds: ag.Rounds,
			EndSeq:    ag.EndSeq,
			LastMsgAt: collabLastMsgAtLocked(st, ag.ID),
		}
	}
	var out []collabWaitTarget
	if len(refs) == 0 {
		for _, ag := range st.Agents {
			out = append(out, pick(ag))
		}
		return out, nil
	}
	for _, ref := range refs {
		ag := findCollabAgent(st, ref)
		if ag == nil {
			return nil, fmt.Errorf("没有名为 %s 的协同 agent(用 agent_inbox 看当前有谁)", ref)
		}
		out = append(out, pick(ag))
	}
	return out, nil
}

// collabLastMsgAtLocked 某个 agent 发给主对话的消息里最新的时间戳。
// 用时间戳而不是「未读」判定:主对话在等待时,来信可能已经被「即时送达」
// 注入成引导并标记已读,但事件确实发生了,等待必须醒来。
func collabLastMsgAtLocked(st *collabState, from string) int64 {
	var at int64
	for _, msg := range st.Mail {
		if msg.From == from && msg.To == collabMain && msg.At > at {
			at = msg.At
		}
	}
	return at
}

// collabHitReason 判定单个目标是否已经发生了符合 events 的新事情(空串 = 没有)。
func collabHitReason(st *collabState, t collabWaitTarget, ag *collabAgent, events []string) string {
	msgHit, reportHit := false, false
	for _, msg := range st.Mail {
		if msg.From != t.ID || msg.To != collabMain || msg.At <= t.LastMsgAt {
			continue
		}
		msgHit = true
		if msg.Kind == collabKindReport || msg.Kind == collabKindAsk {
			reportHit = true
		}
	}
	// 只有「等待开始时还没结束、现在结束了」才算等到收工。拿「此刻是否终结」直接当
	// 条件会让等待立刻空转命中:目标早在上一次等待之前就收工了,此后每一次 agent_wait
	// 都会在 0.0s 返回同一条「已结束」,模型以为有新进展、于是再等一遍
	// (真实对话里这样空转了 35 次,每次都重灌一份完整状态清单)。
	//
	// 判定用 EndSeq 这个单调计数器而不是「基线是否终结」:目标可能
	// 「终结 → 被 retry 复活 → 再次终结」,比状态字符串会让 done 永久不命中,
	// 于是主对话一直阻塞到超时上限、再等还是等不到(用户报的就是这个)。
	justEnded := ag.EndSeq > t.EndSeq
	ended := "已结束(" + collabStatusText(ag.Status) + ")"
	for _, event := range events {
		switch event {
		case collabWaitMessage:
			if msgHit {
				return "有新来信"
			}
		case collabWaitReport:
			if reportHit {
				return "上报或提问"
			}
		case collabWaitDone:
			if justEnded {
				return ended
			}
		case collabWaitRound:
			if ag.Rounds > t.Rounds {
				return "跑完一轮"
			}
		case collabWaitStatus:
			if ag.Status != t.Status || ag.Rounds != t.Rounds {
				return "状态变化"
			}
		default: // any
			switch {
			case reportHit:
				return "上报或提问"
			case msgHit:
				return "有新来信"
			case justEnded:
				return ended
			case ag.Rounds > t.Rounds:
				return "跑完一轮"
			}
		}
	}
	return ""
}

// collabTerminal 状态是否已终结(不会再产生任何新事件)。
func collabTerminal(status string) bool {
	return status == collabStatusDone || status == collabStatusStopped || status == collabStatusError
}

// collabStalled 状态是否「静止」:不会再自己产生任何事件。
//
// 终结(done/stopped/error)当然静止;**idle 也静止** —— 它不是终结(主对话发条消息
// 它就会再跑),但没人给它消息它永远不会自己动。等待必须把「它停下了」当成一个
// 立刻结束的条件,否则会白等满 timeout(默认 120s、上限 900s),而醒来还渲染
// 「它们还在推进:可以再等一次」——模型照着再等一遍,再白等一遍。用户报的
// 「子 agent 失败后主对话永远卡在等待里」就是这条。
func collabStalled(status string) bool {
	return collabTerminal(status) || status == collabStatusIdle
}

// collabStallGrace 收尾宽限:正常收尾是 endRun → setStatus 两步(毫秒级),
// 中间那一瞬「status 还是 running、runStart 已经清零」不能算静止。
const collabStallGrace = 2 * time.Second

// collabAgentStalled 目标是否静止(调用方持锁)。
//
// 除状态判定外多兜一层:状态写着 running,但本轮运行态早就收掉、且 2 秒以上没人
// 更新 —— 说明收尾路径漏了改状态(或那个 goroutine 已经不在)。把它判成静止,
// 主对话至少能拿到「它不动了」而不是被挂到上限(等待的唯一职责是解除阻塞)。
func collabAgentStalled(ag *collabAgent) bool {
	if ag == nil {
		return true
	}
	if collabStalled(ag.Status) {
		return true
	}
	if ag.Status == collabStatusRunning && ag.runStart == 0 {
		return time.Since(time.UnixMilli(ag.UpdatedAt)) > collabStallGrace
	}
	return false
}

// collabWaitPossible 是否还可能有新事件(所有目标都静止了就没了)。
func collabWaitPossible(st *collabState, base []collabWaitTarget) bool {
	for _, t := range base {
		if ag := findCollabAgent(st, t.ID); !collabAgentStalled(ag) {
			return true
		}
	}
	return false
}

/* ---------------- 等待循环 ---------------- */

// collabWaitOutcome 一次等待的结果。
//
// 这里刻意不带「目标现状」清单:等待的职责是解除阻塞,不是投递产出。
// 主对话是否要读对方的结论,由它自己决定(agent_transcript / agent_inbox / 工作区文件),
// 而把每个目标的轮次/用量/最近一行都塞回结果里,每次都是几百上千字符白灌进上下文 ——
// 实测一次多目标空等的清单约 900 字符,35 次就是 3 万字符。
type collabWaitOutcome struct {
	Hit     bool          // 是否等到了符合条件的事件
	Why     string        // 命中的事件描述(「上报或提问」等)
	Who     string        // 命中者的名字
	Waited  time.Duration // 实际等了多久
	Running bool          // 是否还有目标在跑(决定要不要建议「再等一次」)
	Msgs    []collabMsg   // 顺手取走的未读来信(取走即销账)
	// Already 等待开始时就已经停下(终结/待命,且期间一步没动)的目标名:它们这一轮
	// 不可能产生事件。必须显式告诉模型「去 agent_transcript 取结论」,否则它只会再等一遍。
	Already []string
	// Failed 处于 error 的目标(带失败原因)。这是用户明确要求的那一条:
	// 子 agent 失败时等待要立刻返回**并报错**,由主 agent 决定接着怎么办
	// (agent_retry 继续 / agent_send 换做法 / agent_stop 重派 / 自己干),
	// 不能让主 agent 在「不知道对方已经死了」的情况下继续等。
	Failed []collabWaitNote
	// Stalled 处于 idle(本轮已收尾、没上报)的目标:没人给它消息它不会再动。
	Stalled []collabWaitNote
}

// collabWaitNote 结果里对一个目标的点名(名字 + 一句话状态/原因)。
type collabWaitNote struct {
	Name   string
	Reason string
}

// waitEvents 等目标的事件。ctx 取消(用户点停止)时返回 ctx.Err()。
func (m *collabManager) waitEvents(ctx context.Context, mainConv string, a collabWaitArgs) (collabWaitOutcome, error) {
	start := time.Now()
	m.mu.Lock()
	base, err := m.waitBaselineLocked(mainConv, a.Refs)
	m.mu.Unlock()
	if err != nil {
		return collabWaitOutcome{}, err
	}
	if len(base) == 0 {
		return collabWaitOutcome{}, fmt.Errorf("当前没有协同 agent(先用 agent_spawn 派一个)")
	}
	deadline := start.Add(a.Timeout)
	for {
		m.mu.Lock()
		st := m.load(mainConv)
		hitID, why := "", ""
		for _, t := range base {
			ag := findCollabAgent(st, t.ID)
			if ag == nil {
				continue
			}
			if r := collabHitReason(st, t, ag, a.Events); r != "" {
				hitID, why = t.ID, r
				break
			}
		}
		possible := collabWaitPossible(st, base)
		// 有目标在等待期间失败:立刻结束等待(哪怕别的目标还在跑)。失败是主 agent
		// 必须马上知道的坏消息 —— 让它先把这一摊处理掉(retry / 换做法 / 自己干),
		// 而不是被另一个目标的进度拖着继续堵在这里、等满了才发现有个已经死了。
		failNow := false
		for _, t := range base {
			if ag := findCollabAgent(st, t.ID); ag != nil &&
				ag.Status == collabStatusError && ag.EndSeq > t.EndSeq {
				failNow = true
				break
			}
		}
		var w *collabWaiter
		if hitID == "" && possible && !a.Once && !failNow {
			w = m.addWaiterLocked()
		}
		m.mu.Unlock()

		if hitID != "" {
			return m.waitCollect(mainConv, base, hitID, why, start), nil
		}
		remain := time.Until(deadline)
		if !possible || a.Once || remain <= 0 || failNow {
			// 失败、不会再有事件(目标都停下了)、只查一次、或已到时限:返回现状
			return m.waitCollect(mainConv, base, "", "", start), nil
		}
		timer := time.NewTimer(remain)
		select {
		case <-w.ch:
			// 被唤醒:信号已把该 waiter 从注册表移除,下一轮重新判定并重新注册
			timer.Stop()
		case <-timer.C:
			m.dropWaiter(w)
			return m.waitCollect(mainConv, base, "", "", start), nil
		case <-ctx.Done():
			timer.Stop()
			m.dropWaiter(w)
			return collabWaitOutcome{}, ctx.Err()
		}
	}
}

// waitCollect 收口:顺手取走目标发来的未读信 + 收集目标现状。
func (m *collabManager) waitCollect(mainConv string, base []collabWaitTarget, hitID, why string, start time.Time) collabWaitOutcome {
	ids := make(map[string]bool, len(base))
	for _, t := range base {
		ids[t.ID] = true
	}
	out := collabWaitOutcome{
		Hit:    hitID != "",
		Why:    why,
		Waited: time.Since(start),
		Msgs:   m.takeUnreadFrom(mainConv, ids),
	}
	m.mu.Lock()
	st := m.load(mainConv)
	for _, t := range base {
		ag := findCollabAgent(st, t.ID)
		if ag == nil {
			continue
		}
		if ag.ID == hitID {
			out.Who = ag.Name
		}
		// 只有真的还有活跃循环才算「在跑」:idle 是待命,把它算成在跑会让结果里
		// 出现「它们还在推进:可以再等一次」——它不动,再等必然白等。
		if ag.Status == collabStatusRunning {
			out.Running = true
		}
		// 失败/停下必须点名:这两类目标不会再有事件,而且主 agent 要靠它决定下一步
		switch ag.Status {
		case collabStatusError:
			out.Failed = append(out.Failed, collabWaitNote{Name: ag.Name, Reason: ag.LastLine})
		case collabStatusIdle:
			out.Stalled = append(out.Stalled, collabWaitNote{Name: ag.Name, Reason: ag.LastLine})
		}
		// 基线就停下、期间一步没动:本轮不会再为它醒来(失败/待命另有专段,不重复点)
		if collabStalled(t.Status) && collabAgentStalled(ag) &&
			ag.EndSeq == t.EndSeq && ag.Rounds == t.Rounds {
			out.Already = append(out.Already, ag.Name)
		}
	}
	m.mu.Unlock()
	return out
}

// takeUnreadFrom 取走「指定发送者发给主对话」的未读消息(取走即销账)。
// 与 unreadFor 的区别:只动这些发送者的消息,别家 agent 的来信留在信箱里。
func (m *collabManager) takeUnreadFrom(mainConv string, fromIDs map[string]bool) []collabMsg {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	var out []collabMsg
	changed := false
	for i := range st.Mail {
		msg := &st.Mail[i]
		if msg.To != collabMain || msg.Read || !fromIDs[msg.From] {
			continue
		}
		msg.Read = true
		out = append(out, *msg)
		changed = true
	}
	if changed {
		m.saveLocked(mainConv, st)
	}
	return out
}

/* ---------------- 结果渲染 ---------------- */

// collabWaitNoteNames 取一组点名的名字(渲染用)。
func collabWaitNoteNames(notes []collabWaitNote) []string {
	out := make([]string, 0, len(notes))
	for _, n := range notes {
		out = append(out, n.Name)
	}
	return out
}

// collabRenderWait 把一次等待结果渲染成工具返回文本。
//
// 只回「阻塞为什么结束」:等到了什么、等了多久、还剩谁在跑。目标干了什么、
// 产出在哪,一律让模型自己决定要不要查(agent_transcript / agent_inbox / 工作区文件)——
// 等待期间对方的工作大多数时候主对话并不需要读,自动附上等于每等一次就灌一份产出。
// 唯一随结果带出的是「等到的那封信」:它是事件本身,且已取走销账(agent_inbox 不会再给),
// 不返回就等于把消息丢掉。
func collabRenderWait(m *collabManager, mainConv string, a collabWaitArgs, out collabWaitOutcome, agNames []string) string {
	var b strings.Builder
	target := "协同 agent"
	if len(agNames) > 0 {
		target = strings.Join(agNames, "、")
	}
	waited := fmt.Sprintf("%.1fs", out.Waited.Seconds())
	switch {
	case out.Hit:
		fmt.Fprintf(&b, "等到了:「%s」%s(等了 %s)。\n", out.Who, out.Why, waited)
	case len(out.Failed) > 0:
		// 失败就是失败:开头第一句必须让模型看见「等待是被打断的,不是等满了」,
		// 否则它读到下面的「这么久没动静」会以为自己该再等一次。
		fmt.Fprintf(&b, "等待被中断:「%s」运行失败(等了 %s),它不会再有事件。\n",
			strings.Join(collabWaitNoteNames(out.Failed), "、"), waited)
	case len(out.Stalled) > 0:
		fmt.Fprintf(&b, "等待被中断:「%s」已经停下、不会再自己动(等了 %s)。\n",
			strings.Join(collabWaitNoteNames(out.Stalled), "、"), waited)
	default:
		fmt.Fprintf(&b, "等了 %s,%s 没有%s。\n", waited, target, collabWaitEventsText(a.Events))
	}
	// 失败与停下必须先讲清楚:这两类目标不会再有事件,而主 agent 要靠这条信息
	// 决定下一步(用户原话:「等待应当立即返回并报错,让主 agent 决定接下来应该
	// 怎么做,是否继续或者咋样,而不是直接卡死在那儿永远阻塞」)。
	if len(out.Failed) > 0 {
		b.WriteString("\n## 运行失败(这一轮已中断,不会再有事件)\n")
		for _, f := range out.Failed {
			reason := strings.TrimSpace(f.Reason)
			if reason == "" {
				reason = "运行失败"
			}
			fmt.Fprintf(&b, "- %s:%s\n", f.Name, reason)
		}
		b.WriteString("\n接着怎么办由你定:agent_retry 让它从中断处继续(推荐,上下文与已完成的产出都保留、" +
			"不会重做一遍)、agent_send 换个做法再唤起它、agent_stop 销毁后重新派单,或者你自己把剩下的活干完。\n")
	}
	if len(out.Stalled) > 0 {
		b.WriteString("\n## 已经停下(本轮已收尾,没有上报)\n")
		for _, s := range out.Stalled {
			reason := strings.TrimSpace(s.Reason)
			if reason == "" {
				reason = "本轮结束"
			}
			fmt.Fprintf(&b, "- %s:%s\n", s.Name, reason)
		}
		b.WriteString("\n它在待命:没有新消息就不会再自己动。要它继续用 agent_retry(或 agent_send 补一句指令)," +
			"要看它已经做了什么用 agent_transcript。\n")
	}
	// 开始等待之前就已经收工的目标:它们不会再有任何事件。不点明这一点,
	// 模型就会一次次回来等它们。要不要读它的产出由模型自己决定。
	if len(out.Already) > 0 && (out.Hit || out.Running) {
		fmt.Fprintf(&b, "\n%s 在你开始等待之前就已经结束,不会再有任何事件;要看它的结论或产出用 agent_transcript 读。\n",
			strings.Join(out.Already, "、"))
	}
	if len(out.Msgs) > 0 {
		b.WriteString("\n## 等到的那封信(已取走,不会重复返回)\n")
		for i, msg := range out.Msgs {
			fmt.Fprintf(&b, "%d. [%s] %s:%s\n", i+1, collabKindText(msg.Kind), m.nameOf(mainConv, msg.From), msg.Text)
		}
	}
	if !out.Hit {
		switch {
		case len(out.Failed) > 0 && out.Running:
			// 失败与仍在跑的并存:先说清「先处理失败,再回来等剩下的」
			b.WriteString("\n还有目标在跑:先把上面这个失败的决定了(重试 / 换做法 / 销毁重派 / 自己接手)," +
				"之后再 agent_wait 等其余目标的进展。")
		case a.Once:
			b.WriteString("\n(这是「只查一次」。要等它自己推进就再调一次 agent_wait,不要用 agent_inbox 小步轮询——每次轮询都要付一次模型请求。)")
		case out.Running:
			b.WriteString("\n它们还在推进:可以再等一次(agent_wait),或趁这段时间做别的活;不要用 agent_inbox 反复轮询。")
		case len(out.Failed) > 0 || len(out.Stalled) > 0:
			b.WriteString("\n目标都已经停下或失败,不会有新事件了:等下去没有意义,按上面的选项决定下一步。")
		default:
			b.WriteString("\n它们都已经结束,不会有新事件了。要看结论用 agent_transcript 读对方,或用 agent_inbox 汇总。")
		}
	}
	return strings.TrimSpace(b.String())
}

/* ---------------- 工具 ---------------- */

func init() {
	registerTool(&Tool{
		Name: "agent_wait",
		// 阻塞式等待:不能算只读(它会取走未读信),也不能进并发预取
		ReadOnly: false,
		// 自己控制等待上限(默认 120s、最多 900s),引擎不再套 300s 硬超时
		NoTimeout: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"agent": { "type": "string", "description": "等谁:协同 agent 的名字或 id;多个用逗号分隔;留空或写 * = 任意一个(与 agents 同义,二选一即可)" },
				"agents": {
					"type": "array",
					"items": { "type": "string" },
					"description": "同时等待的目标列表(名字或 id):传一个元素就是等单个,传多个就是「其中任意一个先发生」。留空 = 任意协同 agent"
				},
				"event": {
					"type": "string",
					"enum": ["any", "message", "report", "done", "round", "status", "report,done", "report,message"],
					"description": "等什么:report = 它上报结论或提问(最常用);done = 它收工(完成/出错/销毁);message = 任何来信;round = 跑完一轮;status = 状态变化;any = 以上任一(默认)。要同时等几件事用逗号分隔,如 report,done"
				},
				"timeout_sec": { "type": "number", "description": "最多等多少秒(默认 120,上限 900;传 0 或 -1 = 只查一次当前状态,立即返回)" }
			},
			"required": []
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Agent string   `json:"agent"`
				Many  []string `json:"agents"`
				Event string   `json:"event"`
				// 指针:区分「没传」(默认 120s)与「传了 0」(只查一次)
				TimeoutSec *float64 `json:"timeout_sec"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			m, err := collabMgr(ctx)
			if err != nil {
				return "", err
			}
			mainConv, self, err := collabCallSite(ctx)
			if err != nil {
				return "", err
			}
			if self != collabMain {
				return "", fmt.Errorf("协同 agent 不能等待别人(两个协同 agent 互相等就会一起卡住):" +
					"要同步就用 agent_ask / agent_report 发消息,消息会在你下一次请求前出现")
			}
			// agent 与 agents 合并:都允许逗号分隔的多个名字,空 = 任意
			refs := collabWaitRefs(p.Agent, p.Many)
			events := collabWaitEventsOf(p.Event)
			sec := float64(collabWaitDefaultSec)
			if p.TimeoutSec != nil {
				sec = *p.TimeoutSec
			}
			// 0 与 -1 都表示「只查一次当前状态」,不阻塞
			once := sec <= 0
			if once {
				sec = 0
			}
			if sec > collabWaitMaxSec {
				sec = collabWaitMaxSec
			}
			a := collabWaitArgs{Refs: refs, Events: events, Timeout: time.Duration(sec * float64(time.Second)), Once: once}

			// 先校验目标再登记等待:名字写错时不该先在界面上闪一下「正在等待」
			for _, ref := range refs {
				if _, ok := m.get(mainConv, ref); !ok {
					return "", fmt.Errorf("没有名为 %s 的协同 agent(用 agent_inbox 看当前有谁)", ref)
				}
			}

			// 登记「主对话正在等待」:主 agent 卡在这里的这段时间,面板必须看得出来
			names := refs
			if len(names) == 0 {
				names = []string{"任意协同 agent"}
			}
			since := time.Now().UnixMilli()
			m.setWait(mainConv, &collabWaitState{
				Agents: refs, Event: strings.Join(events, ","), Since: since,
				Summary: fmt.Sprintf("等待 %s 的%s", strings.Join(names, "、"), collabWaitEventsText(events)),
			})
			out, werr := m.waitEvents(ctx, mainConv, a)
			m.clearWait(mainConv, since)
			if werr != nil {
				return "", werr
			}
			return collabRenderWait(m, mainConv, a, out, names), nil
		},
	})
}
