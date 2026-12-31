package agent

import "strings"

/* ================= 引导注入(不中断本轮的纠错) ================= */

type guidanceItem struct {
	id, text string
}

// InjectGuidance 向指定对话正在运行的请求投递一条「引导」。
//
// 用户发现模型的行为偏离预期时,不必打断本轮(打断会丢掉上下文与已生成的内容),
// 只需发一条引导:引擎在模型下一次请求前把它作为 user 消息追加到消息序列末尾,
// 模型随即带着这条纠错继续同一个任务,此前所有工具结果与输出都保留。
//
// 返回 false 表示该对话当前没有正在运行的请求(调用方自行保留原消息)。
func (e *Engine) InjectGuidance(convId, text string) bool {
	return e.InjectGuidanceFor(convId, "", "", text)
}

// InjectGuidanceFor 将桌面引导绑定到点击时的请求，避免迟到的 IPC 串入下一轮。
// id 只用于通知前端，不拼进模型上下文。协同信箱仍可按对话投递。
func (e *Engine) InjectGuidanceFor(convId, requestID, id, text string) bool {
	text = strings.TrimSpace(text)
	if convId == "" || text == "" {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	rid, ok := e.convStream[convId]
	if !ok || (requestID != "" && rid != requestID) {
		return false
	}
	if e.guidance == nil {
		e.guidance = map[string][]guidanceItem{}
	}
	e.guidance[rid] = append(e.guidance[rid], guidanceItem{id: id, text: text})
	return true
}

// takeGuidance 取走某请求的全部待注入引导(没有则返回 nil)。
func (e *Engine) takeGuidance(requestId string) []guidanceItem {
	e.mu.Lock()
	defer e.mu.Unlock()
	gs := e.guidance[requestId]
	if len(gs) == 0 {
		return nil
	}
	delete(e.guidance, requestId)
	return gs
}

// hasGuidance 某请求是否有待注入引导:无工具调用的收尾分支据此判断
// 「是不是该结束」(有引导时要把本轮答复留作中间产物,继续跑)。
func (e *Engine) hasGuidance(requestId string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.guidance[requestId]) > 0
}

// applyGuidance 把本轮进行中用户投递的引导作为 user 消息追加到消息序列末尾,
// 本次请求即带上(不打断本轮,已生成内容与工具结果全部保留)。验收会话同步记下
// 引导并清掉旧清单与交付放行状态。返回追加后的 messages。
func (e *Engine) applyGuidance(host Host, req StreamRequest, gate *verification, guard *loopGuard, messages []map[string]any) []map[string]any {
	gs := e.takeGuidance(req.RequestId)
	if len(gs) == 0 {
		return messages
	}
	guard.reset()
	if gate != nil {
		for _, g := range gs {
			gate.guidance = append(gate.guidance, g.text)
		}
		gate.criteria = nil
		gate.lastChecks = nil
		gate.delivering = false
		_ = gate.save()
	}
	for _, g := range gs {
		messages = append(messages, map[string]any{"role": "user", "content": g.text})
		host.Emit(StreamEvent{Kind: "guidance", ConvId: req.ConvId, RequestId: req.RequestId, Content: g.text, GuidanceID: g.id})
	}
	return messages
}
