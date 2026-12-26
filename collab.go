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
 *   ③ 与主对话共享工作区;模型与思考强度默认跟随主对话,用户可在设置里为协同
 *      agent 单独指定(CollabModel / CollabThinking,见 collab_run.go 的
 *      resolveCollabModel / resolveCollabThinking)。协同 agent 的 convId 是 cl-*,
 *      workspaceFor / CurrentModel 经 collabOwnerConv 映射回主对话(见 workspace.go、
 *      stream_model.go)。
 *
 * shortcut: 协同 agent 续跑只带纯文本历史(任务原话 + 各轮结论),工具往返细节
 * 不跨轮保留。跨轮保住工具结果成为刚需时,再让引擎导出 messages 快照。
 */

const (
	// collabDefaultMaxAgents 同一主对话允许的协同 agent 数默认上限(防止一句话开一堆烧钱)。
	// 实际上限由设置 CollabMaxAgents 决定(0 = 关闭派单),见 collabManager.maxAgentsLimit。
	collabDefaultMaxAgents = 5
	// collabTranscriptDefault 「读对方最近若干条消息」的默认条数。
	collabTranscriptDefault = 20
	// collabMsgKeep 每个主对话信箱保留的消息条数(超出丢最旧的)。
	collabMsgKeep = 300
	// collabTurnKeep 每个协同 agent 保留的纯文本历史条数(续跑用)。
	collabTurnKeep = 60
	// collabLogKeep 每个协同 agent 保留的过程日志行数(环形,超出丢最旧)。
	collabLogKeep = 400
	// collabLogViewMax 一次快照带给前端的日志行数(全量快照只用于面板重开,
	// 运行中的增量行走 collab:progress 事件;给太多会让每次刷新都很重)。
	collabLogViewMax = 200
	// collabLiveTail 面板上「它此刻在写什么」保留的字符数(正文尾部)。
	collabLiveTail = 1200
	// collabRecentToolsKeep 最近工具名的记录个数(前端面板已按用户要求删掉「工具调用」行,
	// 字段仍随快照下发;更早的截掉)。
	collabRecentToolsKeep = 6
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

// collabKindText 把信箱消息种类译成可读词(过程日志用)。
func collabKindText(kind string) string {
	switch kind {
	case collabKindTask:
		return "派单"
	case collabKindGuide:
		return "引导"
	case collabKindAnswer:
		return "回答"
	case collabKindAsk:
		return "提问"
	case collabKindReport:
		return "上报"
	case collabKindNote:
		return "互递"
	}
	return kind
}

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

// collabLogLine 协同 agent 过程日志的一行。面板「过程」页按它滚出来 ——
// 用户对协同 agent 的要求是「不能是黑箱:每次请求、干了什么、输出了什么都要看得见」。
type collabLogLine struct {
	At   int64  `json:"at"`
	Kind string `json:"kind"` // 见下面的 collabLog* 常量
	Text string `json:"text"`
}

// 过程日志的行种类(只用于前端着色,不影响后端逻辑)。
const (
	collabLogStart  = "start"  // 一轮开始
	collabLogThink  = "think"  // 开始思考 / 思考结束
	collabLogText   = "text"   // 开始输出正文 / 正文结束(字数)
	collabLogTool   = "tool"   // 调用工具(带参数摘要)
	collabLogResult = "result" // 工具结果(带结果摘要)
	collabLogUsage  = "usage"  // token 用量
	collabLogMsg    = "msg"    // 信箱消息(来信/发信)
	collabLogErr    = "err"    // 出错
	collabLogDone   = "done"   // 本轮结束
	collabLogStatus = "status" // 状态变更
)

// collabUsage 协同 agent 累计的 token 用量(面板显示「它烧了多少」)。
//
// 四个字段与主对话 ConversationUsage 同口径:状态栏的「总 token / 缓存命中率」要把
// 协同 agent 的花费算进「当前对话的总消耗」,缓存命中率就得有分子(CacheHitTokens)。
type collabUsage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	CacheHitTokens   int `json:"cacheHitTokens"`
	ReasoningTokens  int `json:"reasoningTokens"`
}

// add 累加一次模型调用的用量。
func (c *collabUsage) add(u *agent.Usage) {
	if u == nil {
		return
	}
	c.PromptTokens += u.PromptTokens
	c.CompletionTokens += u.CompletionTokens
	c.CacheHitTokens += u.CacheHitTokens
	c.ReasoningTokens += u.ReasoningTokens
}

// collabAgent 一个协同 agent 的完整状态。
type collabAgent struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Task     string `json:"task"` // 派单原话(含主对话给的背景)
	MainConv string `json:"mainConv"`
	Status   string `json:"status"`
	Rounds   int    `json:"rounds"`   // 已经跑过的对话轮数(每唤醒一次 +1)
	LastLine string `json:"lastLine"` // 最近一条活动(面板显示用)
	// EndSeq 进入终结态(done/stopped/error)的累计次数,单调递增。
	// 「收工」事件的判定必须靠它而不是比状态字符串:目标可能「终结 → 被 retry 复活
	// → 再次终结」,拿「基线是否终结」当条件会让 event=done 永久不命中(主对话于是
	// 一直阻塞到超时上限,再等还是等不到)。Rounds 能跨复活,EndSeq 同理。
	EndSeq    int             `json:"endSeq"`
	CreatedAt int64           `json:"createdAt"`
	UpdatedAt int64           `json:"updatedAt"`
	Turns     []collabTurn    `json:"turns"`
	Log       []collabLogLine `json:"log,omitempty"` // 过程日志(环形,collabLogKeep)
	Usage     collabUsage     `json:"usage"`
	Model     string          `json:"model"`     // 最近一轮用的模型
	ToolCalls int             `json:"toolCalls"` // 累计工具调用次数
	LastReply string          `json:"lastReply"` // 最近一轮的正文(面板「输出」页)
	ElapsedMs int64           `json:"elapsedMs"` // 累计运行耗时(各轮相加)
	// RecentTools 本轮调用过的工具名(按调用顺序,只留最近 collabRecentToolsKeep 个)。
	// 前端面板已按用户要求删掉「工具调用」行,字段保留随快照下发;
	// 工具调用的明细在「过程」页(工具/结果逐行)。
	RecentTools []string `json:"recentTools,omitempty"`

	// 运行时字段(不落盘):取消函数与正在跑的请求 id
	cancel    func() `json:"-"`
	requestId string `json:"-"`
	// 本轮开始时刻(运行中面板据此算「已跑 Ns」),非运行中为 0
	runStart int64 `json:"-"`
	// liveText 正在生成的正文尾部(面板显示「它此刻在写什么」)
	liveText string `json:"-"`
}

// collabState 一个主对话的协同状态(agent 列表 + 信箱 + id 序号)。
type collabState struct {
	Agents []*collabAgent `json:"agents"`
	Mail   []collabMsg    `json:"mail"`
	Seq    int64          `json:"seq"`
	// UsageTotal 该对话全部协同 agent 的累计用量(含已销毁的)。
	// 状态栏把「总 token / 缓存命中」按「这个对话烧了多少」合并显示,所以它必须
	// 单调增长:从单个 agent 的 Usage 求和会在它被销毁后把数字往回扣。
	UsageTotal collabUsage `json:"usageTotal"`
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
	// waiters 正在等协同事件的工具调用(每个 agent_wait 注册一个)。
	// 任何「状态/信箱变化」都唤醒它们,唤醒后由等待方自己重新判定条件
	// —— 判定只写在 collab_wait.go 一处,信号点不需要认识事件语义。
	waiters map[*collabWaiter]struct{}
	// waits 主对话 id → 当前正在进行的等待(只用于面板展示,不落盘:
	// 进程重启后没有任何等待)。
	waits map[string]*collabWaitState
	// logHook 协同过程的通知回调(前端刷新/测试断言用;为空时只更新状态)
	logHook func(mainConv string, ev CollabEvent)
	// injectHook 往「正在运行的对话」即时投递一条 user 消息(引擎的引导机制)。
	// 返回 false 表示该对话当前没在跑,消息只能留在信箱里等下次运行(见 send)。
	injectHook func(convId, text string) bool
	// maxAgents 返回当前用户设置的最大协同 agent 数(0 = 关闭派单)。
	// 为空时回退默认值 5(单测/直接 newCollabManager 的调用方)。
	maxAgents func() int
}

// maxAgentsLimit 取当前生效的协同 agent 数上限;0 表示关闭派单。
func (m *collabManager) maxAgentsLimit() int {
	if m != nil && m.maxAgents != nil {
		return m.maxAgents()
	}
	return collabDefaultMaxAgents
}

func newCollabManager() *collabManager {
	return &collabManager{
		states:      map[string]*collabState{},
		mainHistory: map[string][]agent.ChatMsg{},
		mainPrompt:  map[string]string{},
		waiters:     map[*collabWaiter]struct{}{},
		waits:       map[string]*collabWaitState{},
	}
}

// collabOwners 协同 agent 的 convId → 主对话 id。
// workspaceFor 这类**包级**函数据此把 cl-* 归属回主对话
// (协同 agent 与主对话共享工作区,不另建一套)。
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

/* ---------------- 过程可见性(面板「过程」「输出」页的数据源) ---------------- */

// logLine 追加一行过程日志(不落盘:一行一行写盘太重,落盘由状态变更顺带完成)。
func (m *collabManager) logLine(mainConv, agentId, kind, text string) {
	text = strings.TrimSpace(text)
	// 日志行自身也是一行文本:不允许它把面板撑爆
	if text == "" {
		return
	}
	now := time.Now().UnixMilli()
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.load(mainConv)
	ag := findCollabAgent(st, agentId)
	if ag == nil {
		return
	}
	appendLogLocked(ag, kind, text)
	ag.UpdatedAt = now
}

// appendLogLocked 往环形日志里追加一行(调用方已持锁)。
func appendLogLocked(ag *collabAgent, kind, text string) {
	ag.Log = append(ag.Log, collabLogLine{At: time.Now().UnixMilli(), Kind: kind, Text: text})
	if len(ag.Log) > collabLogKeep {
		ag.Log = ag.Log[len(ag.Log)-collabLogKeep:]
	}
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

/* ---------------- 查询 ---------------- */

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
	// 过程可见性(面板):日志尾部、累计用量/耗时、最近一轮正文、正在写的正文尾部
	Log          []collabLogLine `json:"log"`
	Usage        collabUsage     `json:"usage"`
	Model        string          `json:"model"`
	ToolCalls    int             `json:"toolCalls"`
	LastReply    string          `json:"lastReply"`
	ElapsedMs    int64           `json:"elapsedMs"`
	Live         string          `json:"live"`
	RecentTools  []string        `json:"recentTools"`
	RunStartedAt int64           `json:"runStartedAt"` // >0 = 正在跑(面板实时算已用时长)
}

// view 把内部结构转成只读视图(不含落盘/运行字段)。
func (ag *collabAgent) view() collabAgentView {
	v := collabAgentView{
		ID: ag.ID, Name: ag.Name, Task: ag.Task, Status: ag.Status,
		Rounds: ag.Rounds, LastLine: ag.LastLine,
		CreatedAt: ag.CreatedAt, UpdatedAt: ag.UpdatedAt,
		Turns: append([]collabTurn(nil), ag.Turns...),
		Usage: ag.Usage, Model: ag.Model, ToolCalls: ag.ToolCalls,
		LastReply: ag.LastReply, ElapsedMs: ag.ElapsedMs, Live: ag.liveText,
		RecentTools:  append([]string(nil), ag.RecentTools...),
		RunStartedAt: ag.runStart,
	}
	// 日志只带尾部:全量快照是给「面板刚打开/切换对话」补历史用的,
	// 运行中新增的行走 collab:progress 事件(见 collab_run.go 的 Emit)。
	if n := len(ag.Log); n > 0 {
		from := n - collabLogViewMax
		if from < 0 {
			from = 0
		}
		v.Log = append([]collabLogLine(nil), ag.Log[from:]...)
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

/* ---------------- 事件(面板) ---------------- */

// CollabEvent 协同过程的进度事件(前端「协同」面板据此刷新,不走 chat:stream)。
type CollabEvent struct {
	ConvId  string `json:"convId"` // 主对话 id
	AgentId string `json:"agentId"`
	Kind    string `json:"kind"` // status | log | live | message | done | wait
	Text    string `json:"text,omitempty"`
	Status  string `json:"status,omitempty"`
	Round   int    `json:"round,omitempty"`
	From    string `json:"from,omitempty"`
	MsgKind string `json:"msgKind,omitempty"`
	// LogKind 过程日志的行种类(start/think/text/tool/result/usage/msg/err/done/status),
	// 前端据它着色。Kind=log 时有效。
	LogKind string `json:"logKind,omitempty"`
	// Wait 主对话当前的等待状态(Kind=wait 时有效;nil = 已不在等待)。
	// 直接把快照带在事件里,前端不必再拉一次 CollabList —— 拉快照是异步的,
	// 等待开始/结束紧挨着发生时,先发起的那次请求可能后返回,用旧值覆盖掉新值
	// (踩过:等待结束后状态栏的脉冲点一直不消失)。
	Wait *collabWaitState `json:"wait,omitempty"`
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
		// 协同 agent 数量上限走用户设置(0 = 关闭派单,默认 5):
		// 不在工具 schema 里写死数字,超限时由 spawn 返回带实际上限的错误让模型停手。
		a.collab.maxAgents = func() int {
			return a.loadSettings().CollabMaxAgents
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
