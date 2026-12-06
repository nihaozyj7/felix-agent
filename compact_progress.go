package main

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"felix/agent"
)

/* ================= 压缩过程可见性 =================
 *
 * 压缩是「用户看得见、等得起」的动作:子 agent 逐段读原文可能要跑几分钟。
 * 之前它只有一句「正在压缩…」的静态文案,面板一关连这句都没了,界面完全静止
 * 而网关还在请求 —— 用户完全无法判断是卡死还是正常。
 *
 * 两条通道:
 *   - 自动压缩(引擎在工具循环里发起):包成气泡里的一张虚拟工具卡片,
 *     走 chat:stream —— tool_begin / tool_progress / tool_result 三段。
 *   - 手动压缩(上下文面板按钮):没有请求流、没有播放器,走独立 topic
 *     compact:progress;前端据此在面板内渲染过程视图,并在状态栏常驻显示。
 *
 * 卡片与事件都只是「给人看的」:压缩结果不进模型上下文(前端 toHistory 只取正文段),
 * compact_context 也不是模型可调用的工具。
 */

const (
	// compactToolName 气泡里那张压缩卡片的「工具名」(虚拟工具,不在工具 schema 里)。
	compactToolName = "compact_context"
	// compactProgressTopic 手动压缩的进度事件名。
	compactProgressTopic = "compact:progress"
)

// compactSegSeq 虚拟工具段的 id 序号:同一次请求里可能压缩多次,段 id 不能重复。
var compactSegSeq atomic.Uint64

// compactCard 气泡里那张「压缩上下文」卡片(自动压缩路径)。
// nil 卡片是合法状态(测试/无宿主时所有方法空操作)。
type compactCard struct {
	host   agent.Host
	convId string
	reqId  string
	segId  string
	round  int
}

// startCompactCard 打开压缩卡片;无宿主(单测直连 host 方法、ACP 无 GUI)时返回 nil。
func (a *App) startCompactCard(ctx context.Context, convId string) *compactCard {
	host := agent.HostFrom(ctx)
	if host == nil {
		return nil
	}
	segId := fmt.Sprintf("compact-%s-%d", agent.RequestId(ctx), compactSegSeq.Add(1))
	c := &compactCard{
		host:   host,
		convId: convId,
		reqId:  agent.RequestId(ctx),
		segId:  segId,
		round:  agent.CompactRound(ctx),
	}
	host.Emit(agent.StreamEvent{
		Kind: "tool_begin", ConvId: convId, RequestId: c.reqId,
		SegId: segId, CallId: segId, Tool: compactToolName, ToolLabel: "压缩上下文",
		Round: c.round,
	})
	return c
}

// progress 推送一条中途进度(更新卡片里正在做的事,不终结它)。
func (c *compactCard) progress(p compactProgress) {
	if c == nil {
		return
	}
	text := p.Text
	if text == "" {
		// 过程日志行:卡片上显示最近一条(气泡里的卡片不适合铺整份日志)
		text = p.Log
	}
	c.host.Emit(agent.StreamEvent{
		Kind: "tool_progress", ConvId: c.convId, RequestId: c.reqId,
		SegId: c.segId, Tool: compactToolName, ToolLabel: "压缩上下文",
		Result: text, CompactPhase: p.Phase, CompactDone: p.Done, CompactTotal: p.Total,
		CompactLog: p.Log != "",
		Silent:     true,
	})
}

// finish 给卡片落终态。errText 非空表示失败/取消(卡片显示失败或已取消)。
func (c *compactCard) finish(result, errText string) {
	if c == nil {
		return
	}
	c.host.Emit(agent.StreamEvent{
		Kind: "tool_result", ConvId: c.convId, RequestId: c.reqId,
		SegId: c.segId, Tool: compactToolName, ToolLabel: "压缩上下文",
		Result: result, Error: errText, Round: c.round,
	})
}

/* ---------------- 手动压缩:进度事件与取消 ---------------- */

// CompactProgressEvent 手动压缩的一次进度快照(topic compact:progress)。
// Phase: prepare | round | read | chapter;终态事件 Phase = finish。
type CompactProgressEvent struct {
	ConvId    string `json:"convId"`
	Phase     string `json:"phase"`
	Text      string `json:"text"`
	Done      int    `json:"done"`
	Total     int    `json:"total"`
	StartedAt int64  `json:"startedAt"` // 起始时刻(ms):前端据此显示已用秒数
	Finished  bool   `json:"finished"`
	Canceled  bool   `json:"canceled,omitempty"`
	Error     string `json:"error,omitempty"`
	/* 过程日志(给人看的滚动列表):每次模型请求/返回/工具结果一行,
	 * 事件带**全量快照**而不是增量 —— 面板中途关掉再打开时靠它恢复上下文,
	 * 否则重开的界面只有最后一句话,又变黑箱。 */
	Logs []CompactLogLine `json:"logs,omitempty"`
	/* LogAppend 这条事件只更新日志列表(阶段/文案沿用上一份):
	 * 日志一行一条,不跟着它重复推一遍阶段文案,否则前端收到的 phase 事件翻倍 */
	LogAppend bool `json:"logAppend,omitempty"`
	/* 终态字段:前端据此回写 compacted 状态与面板结果 */
	Summary      string `json:"summary,omitempty"`
	CoveredCount int    `json:"coveredCount,omitempty"`
	Removed      int    `json:"removed,omitempty"`
	Model        string `json:"model,omitempty"`
	DurationMs   int64  `json:"durationMs,omitempty"`
}

// CompactLogLine 压缩过程日志的一行。
type CompactLogLine struct {
	At   int64  `json:"at"` // 毫秒时间戳
	Text string `json:"text"`
}

const (
	// compactLogCap 一次压缩最多保留多少行日志(够了,再长前端也读不过来)。
	compactLogCap = 400
)

// compactSession 一次运行中的手动压缩(取消句柄 + 最近一次进度 + 过程日志)。
type compactSession struct {
	cancel    context.CancelFunc
	startedAt int64
	last      CompactProgressEvent
	logs      []CompactLogLine
}

// emitCompactProgress 推送手动压缩进度(emitHook 供测试注入)。
func (a *App) emitCompactProgress(ev CompactProgressEvent) {
	if a.compactEmitHook != nil {
		a.compactEmitHook(ev)
		return
	}
	if a.ctx == nil {
		return
	}
	runtime.EventsEmit(a.ctx, compactProgressTopic, ev)
}

// beginCompactSession 登记一次运行中的手动压缩;已有运行中则返回 false。
func (a *App) beginCompactSession(convId string, cancel context.CancelFunc) (int64, bool) {
	a.compactMu.Lock()
	defer a.compactMu.Unlock()
	if _, busy := a.compactRuns[convId]; busy {
		return 0, false
	}
	startedAt := time.Now().UnixMilli()
	a.compactRuns[convId] = &compactSession{
		cancel:    cancel,
		startedAt: startedAt,
		last:      CompactProgressEvent{ConvId: convId, Phase: "prepare", Text: "正在准备压缩…", StartedAt: startedAt},
	}
	return startedAt, true
}

// progressCompactSession 更新运行态并推送进度。
// p.Log 非空表示这是一条过程日志(只追加到滚动列表,不改阶段文案)。
func (a *App) progressCompactSession(convId string, p compactProgress) {
	a.compactMu.Lock()
	s := a.compactRuns[convId]
	if s == nil {
		a.compactMu.Unlock()
		return
	}
	if p.Log != "" {
		line := CompactLogLine{At: time.Now().UnixMilli(), Text: p.Log}
		s.logs = append(s.logs, line)
		if len(s.logs) > compactLogCap {
			s.logs = s.logs[len(s.logs)-compactLogCap:]
		}
		ev := s.last
		ev.Logs = append([]CompactLogLine(nil), s.logs...)
		s.last = ev // 运行态留整份(CompactStatus 靠它给面板补历史)
		// 推送只发增量这一行:整份快照由阶段事件负责,否则每多一行就重发几百行
		out := ev
		out.Logs = []CompactLogLine{line}
		out.LogAppend = true
		a.compactMu.Unlock()
		a.emitCompactProgress(out)
		return
	}
	ev := CompactProgressEvent{
		ConvId: convId, Phase: p.Phase, Text: p.Text,
		Done: p.Done, Total: p.Total, StartedAt: s.startedAt,
		Logs: append([]CompactLogLine(nil), s.logs...),
	}
	// 段总数只在 prepare 时报一次,之后 read 事件里 Total 可能缺(空 ReadFiles),
	// 沿用上一次已知总数,前端进度分母才不会忽有忽无
	if ev.Total == 0 {
		ev.Total = s.last.Total
	}
	s.last = ev
	a.compactMu.Unlock()
	a.emitCompactProgress(ev)
}

// endCompactSession 注销运行态并推送终态事件。
func (a *App) endCompactSession(ev CompactProgressEvent) {
	a.compactMu.Lock()
	s := a.compactRuns[ev.ConvId]
	if s != nil {
		delete(a.compactRuns, ev.ConvId)
		ev.StartedAt = s.startedAt
		ev.DurationMs = time.Now().UnixMilli() - s.startedAt
		ev.Logs = append([]CompactLogLine(nil), s.logs...)
		if ev.Total == 0 {
			ev.Total = s.last.Total
		}
	}
	a.compactMu.Unlock()
	ev.Finished = true
	if ev.Phase == "" {
		ev.Phase = "finish"
	}
	a.emitCompactProgress(ev)
}

// CancelCompact 取消指定对话正在运行的手动压缩;没有运行中的压缩返回 false。
func (a *App) CancelCompact(convId string) bool {
	a.compactMu.Lock()
	s := a.compactRuns[convId]
	a.compactMu.Unlock()
	if s == nil {
		return false
	}
	s.cancel()
	return true
}

// CompactStatus 返回指定对话当前的手动压缩状态(面板打开时同步一次,
// 避免「压缩已开始、事件早已推送过」时面板拿不到进行中的状态)。
// 没有运行中的压缩时返回零值(ConvId 为空)。
func (a *App) CompactStatus(convId string) CompactProgressEvent {
	a.compactMu.Lock()
	defer a.compactMu.Unlock()
	if s := a.compactRuns[convId]; s != nil {
		return s.last
	}
	return CompactProgressEvent{}
}
