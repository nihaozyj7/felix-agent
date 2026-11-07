package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

/* ---------------- 同轮只读工具并行预取 ---------------- */

// parallelSafeTools 允许在同轮内并发执行的工具。
// 只收「无副作用、不需要用户确认、不写共享收集器」的工具:
// 它们的结果只取决于入参,并发执不会互相干扰,也不会改变消息语义。
// 写操作(edit/write)、交互类(ask_user/tool_form)、会挂附图的
// (view_image/view_video/show_files)以及 MCP 工具一律留在串行路径。
var parallelSafeTools = map[string]bool{
	"read": true,
	"grep": true,
	"glob": true,
	"ls":   true,
}

// parallelSafeTool 判断工具能否并发预取。
func parallelSafeTool(name string) bool { return parallelSafeTools[name] }

// prefetchResult 预取结果(执行耗时供埋点区分「工具自身耗时」与「等待耗时」)。
type prefetchResult struct {
	result string
	err    error
	ms     int64
}

// prefetchReadOnly 在主循环之前把本轮「只读且权限必然放行」的工具先跑起来,
// 主循环随后按 calls 顺序取结果。
//
// 动机:模型一次要 read 4 个文件时,串行执行等于 4 个完整 IO/子进程往返,
// 墙钟时间线性叠加;并发后几乎等于最慢的那一个。事件与回填仍在主循环里
// 按 calls 顺序产生,协议顺序不变。
//
// 只有「参数级权限判定直接放行」的工具才会预取:任何需要用户确认的调用
// 都必须回到主循环走确认流程,否则会出现「没问用户就已经执行」。
func (e *Engine) prefetchReadOnly(actx context.Context, convId, requestId string, round int, calls []ToolCall, cfg Config, disabled map[string]bool) map[string]chan prefetchResult {
	if len(calls) < 2 {
		return nil
	}
	out := make(map[string]chan prefetchResult)
	for idx, tc := range calls {
		name := tc.Function.Name
		if !parallelSafeTool(name) || disabled[name] {
			continue
		}
		tool, found := e.host.FindTool(name)
		if !found {
			continue
		}
		argsRaw := json.RawMessage(tc.Function.Arguments)
		if len(argsRaw) == 0 || string(argsRaw) == "null" {
			argsRaw = json.RawMessage("{}")
		}
		// 权限不是「直接放行」就不预取(确认流程必须在主循环里走)
		if allowed, _ := DecidePermissionArgs(tool, argsRaw, cfg, false); !allowed {
			continue
		}
		callId := fmt.Sprintf("stream-%d-%d", round, idx)
		ch := make(chan prefetchResult, 1)
		out[tc.ID] = ch
		go func(callId, name string, argsRaw json.RawMessage) {
			start := time.Now()
			tctx, cancel := context.WithTimeout(actx, agentToolTime)
			defer cancel()
			tctx = context.WithValue(tctx, CallIdKey, callId)
			tctx = context.WithValue(tctx, RequestIdKey, requestId)
			// 预取阶段不发事件:tool_begin/tool_result 仍由主循环按序发出,
			// 否则并发 goroutine 直接 Emit 会让「开始/结束」穿插错乱。
			res, err := e.host.ExecuteTool(tctx, name, argsRaw)
			ch <- prefetchResult{result: res, err: err, ms: time.Since(start).Milliseconds()}
			close(ch)
		}(callId, name, argsRaw)
	}
	if len(out) == 0 {
		return nil
	}
	_ = convId
	return out
}
