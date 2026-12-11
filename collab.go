package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"felix/agent"
)

/* ================= 协同 agent(多对话互联) =================
 *
 * 与「子 agent」的区别:协同 agent 不是一次性派生、跑完就丢的调用,而是一条
 * **长期存在的独立对话**——它有自己的上下文、自己的任务、自己的信箱,能与主对话
 * (以及兄弟协同 agent)异步收发消息;主对话也能随时引导、回答提问、读取、销毁它。
 * 用途是「可并行推进的多件事」而主对话只做编排与决策。
 *
 * 三个落点:
 *   ① 会话状态(agent 列表 + 信箱)落在 collab/<主对话id>/collab.json,重启后
 *      面板里仍能看到历史(运行中的状态一律回退为已结束);
 *   ② 协同 agent 的模型调用复用 agent.Engine.Run —— 它本来就是一条对话,
 *      事件走独立 topic collab:progress,不污染主对话气泡;
 *   ③ 与主对话共享工作区与模型:协同 agent 的 convId 是 cl-*,workspaceFor /
 *      CurrentModel 经 collabOwnerConv 映射回主对话(见 workspace.go、stream_model.go)。
 *
 * shortcut: 协同 agent 续跑只带纯文本历史(任务原话 + 各轮结论),工具往返细节
 * 不跨轮保留。跨轮保住工具结果成为刚需时,再让引擎导出 messages 快照。
 */

const (
	// collabMaxAgents 同一主对话同时存活的协同 agent 上限(防止一句话开一堆烧钱)。
	collabMaxAgents = 5
	// collabTranscriptDefault 「读对方最近若干条消息」的默认条数。
	collabTranscriptDefault = 20
	// collabMsgKeep 每个主对话信箱保留的消息条数(超出丢最旧的)。
	collabMsgKeep = 300
	// collabTurnKeep 每个协同 agent 保留的纯文本历史条数(续跑用)。
	collabTurnKeep = 60
	// collabAgentPrefix 协同 agent 的 convId 前缀。
	collabAgentPrefix = "cl-"
	// collabMain peer 名:主对话在信箱里的地址。
	collabMain = "main"
)

// 协同 agent 状态。
const (
	collabStatusRunning = "running" // 正在跑(有活跃的模型调用循环)
	collabStatusIdle    = "idle"    // 有未完成的任务,当前没在跑(等来信/等主 agent 回复)
	collabStatusDone    = "done"    // 自己上报完成
	collabStatusStopped = "stopped" // 被主 agent 或用户销毁
	collabStatusError   = "error"   // 运行失败(错误信息在 LastLine)
)

// 信箱消息种类。
const (
	collabKindTask   = "task"   // 主 → 协同:派单
	collabKindGuide  = "guide"  // 主 → 协同:引导 / 追加指令
	collabKindAnswer = "answer" // 主 → 协同:回答提问
	collabKindAsk    = "ask"    // 协同 → 主 / 兄弟:提问或发言
	collabKindReport = "report" // 协同 → 主:结论上报
	collabKindNote   = "note"   // 协同 → 兄弟:互发消息
)

// collabMsg 信箱里的一条消息。
type collabMsg struct {
	ID   string `json:"id"`
	From string `json:"from"` // collabMain 或协同 agent 的 id
	To   string `json:"to"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	At   int64  `json:"at"`
	Read bool   `json:"read"`
}

// collabTurn 协同 agent 的一段纯文本历史(续跑时回填成对话消息)。
type collabTurn struct {
	Role string `json:"role"` // user | assistant
	Text string `json:"text"`
}

// collabAgent 一个协同 agent 的完整状态。
type collabAgent struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Task      string       `json:"task"` // 派单原话(含主对话给的背景)
	MainConv  string       `json:"mainConv"`
	Status    string       `json:"status"`
	Rounds    int          `json:"rounds"`   // 已经跑过的对话轮数(每唤醒一次 +1)
	LastLine  string       `json:"lastLine"` // 最近一条活动(面板显示用)
	CreatedAt int64        `json:"createdAt"`
	UpdatedAt int64        `json:"updatedAt"`
	Turns     []collabTurn `json:"turns"`

	// 运行时字段(不落盘):取消函数与正在跑的请求 id
	cancel    func() `json:"-"`
	requestId string `json:"-"`
}

// collabState 一个主对话的协同状态(agent 列表 + 信箱 + id 序号)。
type collabState struct {
	Agents []*collabAgent `json:"agents"`
	Mail   []collabMsg    `json:"mail"`
	Seq    int64          `json:"seq"`
}

// collabManager 全部对话的协同状态(内存为准,变更即落盘)。
type collabManager struct {
	mu sync.Mutex
	// states 主对话 id → 协同状态
	states map[string]*collabState
	// mainHistory 主对话最近一次请求的消息历史(协同 agent 读「主 agent 最近 N 条」
	// 用;只存内存:重启后没有活着的协同 agent,不需要持久化这份镜像)
	mainHistory map[string][]agent.ChatMsg
	// mainPrompt 主对话最近一条用户消息(同上)
	mainPrompt map[string]string
	// logHook 协同过程的通知回调(前端刷新/测试断言用;为空时只更新状态)
	logHook func(mainConv string, ev CollabEvent)
	// injectHook 往「正在运行的对话」即时投递一条 user 消息(引擎的引导机制)。
	// 返回 false 表示该对话当前没在跑,消息只能留在信箱里等下次运行(见 send)。
	injectHook func(convId, text string) bool
}

func newCollabManager() *collabManager {
	return &collabManager{
		states:      map[string]*collabState{},
		mainHistory: map[string][]agent.ChatMsg{},
		mainPrompt:  map[string]string{},
	}
}

// collabOwners 协同 agent 的 convId → 主对话 id。
// workspaceFor / CurrentModel 这类**包级**函数据此把 cl-* 归属回主对话
// (协同 agent 与主对话共享工作区与模型,不另建一套)。
var collabOwners sync.Map

// collabOwnerConv 若 convId 是协同 agent,返回它所属的主对话 id。
func collabOwnerConv(convId string) (string, bool) {
	v, ok := collabOwners.Load(convId)
	if !ok {
		return "", false
	}
	s, _ := v.(string)
	return s, s != ""
}

// isCollabConv 判断 convId 是否属于协同 agent。
func isCollabConv(convId string) bool {
	_, ok := collabOwnerConv(convId)
	return ok
}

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
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	if n := collabLiveCount(st); n >= collabMaxAgents {
		return collabAgentView{}, fmt.Errorf("同时最多 %d 个协同 agent(当前 %d 个未结束,先 agent_stop 掉不用的)", collabMaxAgents, n)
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

// collabLiveCount 统计未结束的 agent 数。
func collabLiveCount(st *collabState) int {
	n := 0
	for _, ag := range st.Agents {
		if ag.Status != collabStatusStopped && ag.Status != collabStatusDone {
			n++
		}
	}
	return n
}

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

// setStatus 更新状态/活动行(运行过程中由事件驱动)。
func (m *collabManager) setStatus(mainConv, agentId, status, lastLine string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, agentId)
	if ag == nil {
		return
	}
	ag.Status = status
	if lastLine != "" {
		ag.LastLine = lastLine
	}
	ag.UpdatedAt = time.Now().UnixMilli()
	m.saveLocked(mainConv, st)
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

// addRound 记一轮已跑过的对话。
func (m *collabManager) addRound(mainConv, agentId string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	if ag := findCollabAgent(st, agentId); ag != nil {
		ag.Rounds++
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
	ag.Status = collabStatusStopped
	ag.LastLine = firstNonEmpty(reason, "已销毁")
	ag.UpdatedAt = time.Now().UnixMilli()
	agentId, lastLine := ag.ID, ag.LastLine
	m.saveLocked(mainConv, st)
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

/* ---------------- 查询 ---------------- */

// findCollabAgent 按 id 或名字找 agent(id 精确优先,其次名字精确)。
func findCollabAgent(st *collabState, ref string) *collabAgent {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	for _, ag := range st.Agents {
		if ag.ID == ref {
			return ag
		}
	}
	for _, ag := range st.Agents {
		if ag.Name == ref {
			return ag
		}
	}
	return nil
}

// collabAgentView agent 的只读快照(面板与工具看到的都是拷贝,不暴露内部锁状态)。
type collabAgentView struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Task      string       `json:"task"`
	Status    string       `json:"status"`
	Rounds    int          `json:"rounds"`
	LastLine  string       `json:"lastLine"`
	CreatedAt int64        `json:"createdAt"`
	UpdatedAt int64        `json:"updatedAt"`
	Messages  []collabMsg  `json:"messages"`
	Turns     []collabTurn `json:"turns"`
}

// view 把内部结构转成只读视图(不含落盘/运行字段)。
func (ag *collabAgent) view() collabAgentView {
	v := collabAgentView{
		ID: ag.ID, Name: ag.Name, Task: ag.Task, Status: ag.Status,
		Rounds: ag.Rounds, LastLine: ag.LastLine,
		CreatedAt: ag.CreatedAt, UpdatedAt: ag.UpdatedAt,
		Turns: append([]collabTurn(nil), ag.Turns...),
	}
	return v
}

// list 返回某主对话下全部协同 agent(新的在前),消息只带与它相关的那些。
func (m *collabManager) list(mainConv string) []collabAgentView {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	out := make([]collabAgentView, 0, len(st.Agents))
	for _, ag := range st.Agents {
		v := ag.view()
		for _, msg := range st.Mail {
			if msg.From == ag.ID || msg.To == ag.ID {
				v.Messages = append(v.Messages, msg)
			}
		}
		out = append(out, v)
	}
	return out
}

// get 取单个 agent 的视图。
func (m *collabManager) get(mainConv, ref string) (collabAgentView, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, ref)
	if ag == nil {
		return collabAgentView{}, false
	}
	v := ag.view()
	for _, msg := range st.Mail {
		if msg.From == ag.ID || msg.To == ag.ID {
			v.Messages = append(v.Messages, msg)
		}
	}
	return v, true
}

// transcript 读某个 peer 最近 limit 条消息的正文(协作双方的「读对方对话信息」)。
// ref 为 collabMain 时返回主对话最近的消息(prompt + 历史)。
func (m *collabManager) transcript(mainConv, ref string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = collabTranscriptDefault
	}
	if ref == collabMain || strings.TrimSpace(ref) == "" {
		m.mu.Lock()
		hist := append([]agent.ChatMsg(nil), m.mainHistory[mainConv]...)
		prompt := m.mainPrompt[mainConv]
		m.mu.Unlock()
		lines := make([]string, 0, len(hist)+1)
		for _, h := range hist {
			if txt := strings.TrimSpace(h.Content); txt != "" {
				lines = append(lines, h.Role+": "+collabClip(txt, 1200))
			}
		}
		if p := strings.TrimSpace(prompt); p != "" {
			lines = append(lines, "user: "+collabClip(p, 1200))
		}
		return collabTail(lines, limit), nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, ref)
	if ag == nil {
		return nil, fmt.Errorf("没有名为 %s 的协同 agent", ref)
	}
	var lines []string
	for _, t := range ag.Turns {
		if txt := strings.TrimSpace(t.Text); txt != "" {
			lines = append(lines, t.Role+": "+collabClip(txt, 1200))
		}
	}
	if ag.Task != "" {
		lines = append([]string{"user: " + collabClip(ag.Task, 1200)}, lines...)
	}
	return collabTail(lines, limit), nil
}

// collabTail 取尾部 limit 条。
func collabTail(lines []string, limit int) []string {
	if limit > 0 && len(lines) > limit {
		return lines[len(lines)-limit:]
	}
	return lines
}

// collabClip 单条消息的截断(转录用于「看对方在干什么」,不需要全文)。
func collabClip(s string, limit int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > limit {
		return string(r[:limit]) + "…(已截断)"
	}
	return s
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

// liveAgentIds 返回某主对话下仍在运行/待命的 agent id 列表(事件路由用)。
func (m *collabManager) liveAgentIds(mainConv string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	var out []string
	for _, ag := range st.Agents {
		if ag.Status == collabStatusRunning || ag.Status == collabStatusIdle {
			out = append(out, ag.ID)
		}
	}
	return out
}

/* ---------------- 事件(面板) ---------------- */

// CollabEvent 协同过程的进度事件(前端「协同」面板据此刷新,不走 chat:stream)。
type CollabEvent struct {
	ConvId  string `json:"convId"` // 主对话 id
	AgentId string `json:"agentId"`
	Kind    string `json:"kind"` // status | log | message | done
	Text    string `json:"text,omitempty"`
	Status  string `json:"status,omitempty"`
	Round   int    `json:"round,omitempty"`
	From    string `json:"from,omitempty"`
	MsgKind string `json:"msgKind,omitempty"`
}

/* ---------------- 宿主入口 ---------------- */

// CollabManager 返回协同状态管理器(工具层与前端接口共用)。
// 手工构造的 App(测试)可能没初始化,这里懒创建一次。
func (a *App) CollabManager() *collabManager {
	if a == nil {
		return nil
	}
	a.collabOnce.Do(func() {
		if a.collab == nil {
			a.collab = newCollabManager()
		}
		// 即时送达:收件方正在跑时把消息插进它下一次模型请求(引擎的引导机制,
		// 不打断已生成的内容)。协同 agent 与主对话共用同一个引擎实例 —— 引导注入
		// 按对话 id 寻址,所以协同 agent 的 convId 也能直接注入。
		a.collab.injectHook = func(convId, text string) bool {
			if a.engine == nil || strings.TrimSpace(text) == "" {
				return false
			}
			return a.engine.InjectGuidance(convId, text)
		}
		// 管理器自己产生的事件(消息落信箱、销毁改状态)也必须推到前端:
		// 状态栏的协同入口按「是否还有未销毁的 agent」显隐,不推事件的话
		// 销毁后入口会一直挂着(徽标停在旧数字),面板往来也要等下次轮询才更新。
		a.collab.logHook = func(mainConv string, ev CollabEvent) {
			a.emitCollab(ev)
		}
	})
	return a.collab
}

// collabManagerFrom 从工具执行上下文取协同管理器:工具 handler 只拿得到 agent.Host,
// 宿主的 *App 与协同宿主适配都实现了 CollabManager(),断言后即可使用。
func collabManagerFrom(h agent.Host) *collabManager {
	if p, ok := h.(interface{ CollabManager() *collabManager }); ok {
		return p.CollabManager()
	}
	return nil
}
