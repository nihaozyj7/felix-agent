package agent

import "strings"

/* ================= 引导注入(不中断本轮的纠错) ================= */

// InjectGuidance 向指定对话正在运行的请求投递一条「引导」。
//
// 用户发现模型的行为偏离预期时,不必打断本轮(打断会丢掉上下文与已生成的内容),
// 只需发一条引导:引擎在模型下一次请求前把它作为 user 消息追加到消息序列末尾,
// 模型随即带着这条纠错继续同一个任务,此前所有工具结果与输出都保留。
//
// 返回 false 表示该对话当前没有正在运行的请求(调用方应退回普通发送)。
func (e *Engine) InjectGuidance(convId, text string) bool {
	text = strings.TrimSpace(text)
	if convId == "" || text == "" {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	rid, ok := e.convStream[convId]
	if !ok {
		return false
	}
	if e.guidance == nil {
		e.guidance = map[string][]string{}
	}
	e.guidance[rid] = append(e.guidance[rid], text)
	return true
}

// takeGuidance 取走某请求的全部待注入引导(没有则返回 nil)。
func (e *Engine) takeGuidance(requestId string) []string {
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
