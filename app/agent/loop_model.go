package agent

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

/* ---------------- 模型请求:流式调用、失败重试与恢复 ---------------- */

// streamSegs 当前轮已推给前端的段状态:本次模型尝试已发往前端的段 id
// (think/text 段 id 与工具 callId,尝试失败作废时整体回滚),以及思考/正文段
// 是否仍处于打开状态(下一段开始或轮末负责闭合)。
type streamSegs struct {
	attempt   []string
	lastThink string
	lastText  string
	openThink bool
	openText  bool
}

// beginAttempt 开始一次新的模型尝试:回滚清单只记本次尝试产生的段。
func (s *streamSegs) beginAttempt() {
	s.attempt = nil
}

// closeText 闭合当前打开的正文段(重复调用是空操作)。
func (s *streamSegs) closeText(host Host, req StreamRequest, round int) {
	if !s.openText {
		return
	}
	host.Emit(StreamEvent{Kind: "text_end", ConvId: req.ConvId, RequestId: req.RequestId, SegId: s.lastText, Round: round})
	s.openText = false
}

// rollback 撤回本次失败尝试已推送的段(思考/正文/工具占位),并清掉段状态。
// 只在该尝试真正作废时调用:重试、超限重试、最终失败;用户主动停止与
// finish_reason=length 保留已生成内容(前者是用户选择,后者要用户调高上限后继续)。
func (s *streamSegs) rollback(host Host, req StreamRequest, round int) {
	if len(s.attempt) > 0 {
		host.Emit(StreamEvent{Kind: "rollback", ConvId: req.ConvId, RequestId: req.RequestId,
			SegIds: s.attempt, Round: round})
		s.attempt = nil
	}
	s.lastThink, s.lastText = "", ""
	s.openThink, s.openText = false, false
}

// modelCallOutcome 模型请求阶段的三种结果。
type modelCallOutcome int

const (
	// modelCallOK 拿到了完整响应,调用方按 resp 继续本轮。
	modelCallOK modelCallOutcome = iota
	// modelCallNextRound 上下文超限且已自救,调用方进入下一轮重试同一请求。
	modelCallNextRound
	// modelCallStop 已发终态事件或用户停止,调用方直接返回。
	modelCallStop
)

// modelCallPhase 一轮内的模型请求阶段:流式调用、瞬时失败退避重试、失败尝试段回滚,
// 以及上下文超限自救与终态上报。只依赖传入的宿主与请求状态,不改主循环的其他状态。
type modelCallPhase struct {
	engine     *Engine
	host       Host
	req        StreamRequest
	round      int
	callPrefix string

	ctx      context.Context // 运行取消上下文(流式调用挂它)
	actx     context.Context // 本轮派生上下文(超限自救压缩挂它,携带模型与上下文压力)
	baseURL  string
	apiKey   string
	model    string
	system   string
	messages []map[string]any
	tools    []map[string]any

	thinking        string
	maxOutputTokens int
	compact         *roundCompactPhase // 上下文超限时执行强制压缩自救

	segs      *streamSegs
	firstResp *time.Time // 首个内容/工具增量时刻(请求级,跨轮保留)

	// overflowRecovered 上下文超限自救是否已用过(失败恢复只允许一次,成功响应后复位)。
	overflowRecovered *bool
	// logFail 失败原因(写回主循环的失败埋点)。
	logFail *reqFailure
	// attemptsMade 本轮实际发起的模型调用次数(含失败尝试),失败埋点与输出上限文案用。
	attemptsMade int
}

// run 执行模型请求阶段:同一轮最多重试 modelRetryMax 次(指数退避,可取消),
// 每次失败尝试的段整体回滚;重试耗尽或不可重试时上报终态并返回 modelCallStop。
func (p *modelCallPhase) run() (*Resp, modelCallOutcome) {
	var resp *Resp
	var err error
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			if p.ctx.Err() != nil {
				return nil, modelCallStop // 用户停止
			}
			// 上次失败尝试的残留段整体回滚(失败前可能已吐出半截思考/正文/工具占位),
			// 重试内容以新段呈现,不与失败尝试混在同一气泡或历史里
			p.segs.rollback(p.host, p.req, p.round)
			p.host.Emit(StreamEvent{Kind: "model_retry", ConvId: p.req.ConvId, RequestId: p.req.RequestId,
				Content: fmt.Sprintf("模型调用失败(%v),正在重试(%d/%d)", err, attempt, modelRetryMax)})
			// 可取消退避:等待期间用户停止则立即返回
			timer := time.NewTimer(modelRetryBase << (attempt - 1))
			select {
			case <-timer.C:
			case <-p.ctx.Done():
				timer.Stop()
				return nil, modelCallStop
			}
		}
		attStart := time.Now()
		p.attemptsMade = attempt + 1
		p.segs.beginAttempt()   // 新尝试重新记账,回滚只涉及本次尝试产生的段
		attFirstMs := int64(-1) // 本次尝试首字延迟(负数 = 全程没收到任何增量)
		attThink, attText, attTools := 0, 0, 0
		/* 工具参数增量按批节流上报(前端只用来给「本次请求速度」计数,
		 * 逐片发只会白推事件):攒够 argFlushChars 或隔 argFlushEvery 发一次。 */
		argPending, argLastAt := 0, attStart
		flushArgs := func() {
			if argPending == 0 {
				return
			}
			p.host.Emit(StreamEvent{Kind: "arg_delta", ConvId: p.req.ConvId, RequestId: p.req.RequestId,
				Chars: argPending, Round: p.round})
			argPending, argLastAt = 0, time.Now()
		}
		markAtt := func() {
			if attFirstMs < 0 {
				attFirstMs = time.Since(attStart).Milliseconds()
			}
		}
		markFirstResp := func() {
			if p.firstResp.IsZero() {
				*p.firstResp = time.Now()
			}
		}
		traceCtx := withModelTrace(p.ctx, p.req, p.round, attempt, p.model, attStart)
		lastThinkMs := int64(-1)
		resp, err = streamLLM(traceCtx, p.host.HTTPClient(), p.baseURL, p.apiKey, p.model, p.system, p.messages, p.tools, p.thinking, p.maxOutputTokens, p.round, attempt, StreamIdleTime,
			// 思考段:段 id 变化即新段(think_begin + 首个增量),其余为增量
			func(segId, delta string) {
				markFirstResp()
				markAtt()
				lastThinkMs = time.Since(attStart).Milliseconds()
				attThink += utf8.RuneCountInString(delta)
				if segId != p.segs.lastThink {
					p.host.Emit(StreamEvent{Kind: "think_begin", ConvId: p.req.ConvId, RequestId: p.req.RequestId, SegId: segId, Round: p.round})
					p.segs.lastThink = segId
					p.segs.openThink = true
					p.segs.attempt = append(p.segs.attempt, segId)
				}
				p.host.Emit(StreamEvent{Kind: "think_delta", ConvId: p.req.ConvId, RequestId: p.req.RequestId, SegId: segId, Delta: delta, Round: p.round})
			},
			// 思考段闭合:正文开始或本轮流结束
			func(segId string) {
				if p.segs.openThink {
					p.host.Emit(StreamEvent{Kind: "think_end", ConvId: p.req.ConvId, RequestId: p.req.RequestId, SegId: segId, Round: p.round})
					p.segs.openThink = false
				}
			},
			// 正文段:段 id 变化即新段(text_begin + 首个增量)
			func(segId, delta string) {
				markFirstResp()
				markAtt()
				attText += utf8.RuneCountInString(delta)
				if segId != p.segs.lastText {
					p.host.Emit(StreamEvent{Kind: "text_begin", ConvId: p.req.ConvId, RequestId: p.req.RequestId, SegId: segId, Round: p.round})
					p.segs.lastText = segId
					p.segs.openText = true
					p.segs.attempt = append(p.segs.attempt, segId)
				}
				p.host.Emit(StreamEvent{Kind: "text_delta", ConvId: p.req.ConvId, RequestId: p.req.RequestId, SegId: segId, Delta: delta, Round: p.round})
			},
			// 工具名在流中一出现即显示到工具条(转圈表示执行中)
			func(index int, name string) {
				markFirstResp()
				markAtt()
				attTools++
				callId := fmt.Sprintf("%s-%d-%d", p.callPrefix, p.round, index)
				p.segs.attempt = append(p.segs.attempt, callId)
				p.host.Emit(StreamEvent{Kind: "tool_begin", ConvId: p.req.ConvId, RequestId: p.req.RequestId,
					CallId: callId, Tool: name, ToolLabel: p.host.ToolLabel(name), Round: p.round})
			},
			// 工具参数增量:前端拿它把参数算进「本次请求速度」的分子。
			// 参数是模型输出的大头之一(write 整文件正文、长 JSON),不算进去
			// 那几秒的速度读数会掉到很低,看起来就是在闪。前端只要长度,
			// 所以按批节流上报,不逐片发。
			func(chars int) {
				argPending += chars
				if argPending >= argFlushChars || time.Since(argLastAt) >= argFlushEvery {
					flushArgs()
				}
			},
			// 长编辑只发一次路径预览，不把未完成的参数当成执行期 tool_begin。
			func(index int, name, path string) {
				p.host.Emit(StreamEvent{Kind: "tool_progress", ConvId: p.req.ConvId, RequestId: p.req.RequestId,
					CallId: fmt.Sprintf("%s-%d-%d", p.callPrefix, p.round, index), Tool: name, PreviewPath: path, Round: p.round})
			},
		)
		flushArgs()
		// 网关可能直接关流而 scanner 不报错。主任务与验收都在这里重试，
		// 不能把半截答复交给验收、解析半截验收 JSON 或执行未收完的工具调用。
		// 兼容仅给 finish_reason 或仅给 [DONE] 的上游（思考不算答复）。
		if err == nil && resp.FinishReason == "" {
			switch {
			case !resp.StreamDone:
				err = fmt.Errorf("响应流提前断开(未收到结束标记)")
			case len(resp.ToolCalls) == 0 && strings.TrimSpace(resp.Content) == "":
				err = fmt.Errorf("响应流提前断开(收到结束标记但没有正文或工具调用)")
			}
		}
		// 每次尝试(成功与失败)都落一条诊断埋点:失败时,"等了多久、有没有收到
		// 首字、吐了多少字才断"是区分网络/网关/上游的关键证据,只靠 request_end
		// 的总耗时反推不出来。
		finish := ""
		if resp != nil {
			switch {
			case resp.FinishReason != "":
				finish = resp.FinishReason
			case resp.StreamDone:
				finish = "done"
			}
		}
		ctxLogModelAttempt(p.req, p.round, attempt, time.Since(attStart).Milliseconds(), attFirstMs,
			attThink, attText, attTools, finish, classifyLLMError(err), errText(err), lastThinkMs)
		if err == nil {
			break
		}
		// 上下文超限不是瞬时故障(重试必然同样失败),直接跳出交给自救逻辑
		if IsContextOverflowError(err) {
			break
		}
		// 长思考后断流同样可以恢复。只按尝试次数封顶，不按耗时提前放弃。
		if attempt >= modelRetryMax {
			err = fmt.Errorf("%w（本轮已重试 %d 次仍失败）", err, attempt)
			break
		}
	}
	if err != nil {
		if p.ctx.Err() != nil {
			return nil, modelCallStop
		}
		// 上下文超限自救(见 recoverOverflow):估算没到阈值、上游却判定超窗
		// (用户填的窗口偏大/网关裁剪)时强制压缩后重试同一轮;成功响应前只自救一次。
		if !*p.overflowRecovered && IsContextOverflowError(err) {
			*p.overflowRecovered = true
			// 超限尝试若已吐出半截内容(罕见:网关中途报超窗)也一并回滚
			p.segs.rollback(p.host, p.req, p.round)
			msg := p.compact.recoverOverflow(p.actx)
			if msg == "" {
				return nil, modelCallNextRound
			}
			p.engine.emitTerminal(p.host, p.req, StreamEvent{Kind: "error", ConvId: p.req.ConvId, RequestId: p.req.RequestId, Error: msg})
			*p.logFail = reqFailure{Kind: classifyLLMError(err), Detail: msg, Round: p.round, Attempt: p.attemptsMade}
			return nil, modelCallStop
		}
		// 重试耗尽(或被判定为不可重试):最后一次失败尝试的半截内容同样回滚,
		// 不让它留在气泡里冒充回复或混进后续上下文
		p.segs.rollback(p.host, p.req, p.round)
		p.engine.emitTerminal(p.host, p.req, StreamEvent{Kind: "error", ConvId: p.req.ConvId, RequestId: p.req.RequestId, Error: "模型调用失败:" + err.Error()})
		*p.logFail = reqFailure{Kind: classifyLLMError(err), Detail: err.Error(), Round: p.round, Attempt: p.attemptsMade}
		return nil, modelCallStop
	}
	*p.overflowRecovered = false
	return resp, modelCallOK
}
