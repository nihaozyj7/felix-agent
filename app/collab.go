package main

import (
	"strings"
	"sync"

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
