package main

import (
	"fmt"
	"strings"
	"time"

	"felix/agent"
)

/* ---------------- 读取侧:过程可见性(日志)、快照视图、转录与事件 ---------------- */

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
