package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"runtime/debug"
	"time"
)

/* ---------------- 同轮只读工具并行预取 ---------------- */

// parallelSafeTools 允许在同轮内并发执行的工具。
// 只收「无副作用、不需要用户确认、不写共享收集器」的工具:
// 它们的结果只取决于入参,并发执不会互相干扰,也不会改变消息语义。
// 写操作(edit/write)、交互类(ask_user/tool_form)、会挂附图的
// (view_image/show_files)以及 MCP 工具一律留在串行路径。
var parallelSafeTools = map[string]bool{
	"read": true,
	"grep": true,
	"ls":   true,
}

// parallelSafeTool 判断工具能否并发预取。
func parallelSafeTool(name string) bool { return parallelSafeTools[name] }

// prefetchResult 预取结果(执行耗时供埋点区分「工具自身耗时」与「等待耗时」)。
type prefetchResult struct {
	result string
	err    error
	ms     int64 // 工具自身执行耗时(毫秒,预取 goroutine 实测,不含主循环等待)
}

// prefetchReadOnly 在主循环之前把本轮「只读且权限必然放行」的工具先跑起来,
// 主循环随后按 calls 顺序取结果。
//
// 动机:模型一次要 read 4 个文件时,串行执行等于 4 个完整 IO/子进程往返,
// 墙钟时间线性叠加;并发后几乎等于最慢的那一个。事件与回填仍在主循环里
// 按 calls 顺序产生,协议顺序不变。
//
// 返回值以「本轮调用在 calls 里的绝对下标」(offset+i)为键,**不以模型给的
// tool_call.id 为键**:上游可能不下发 id 或同轮复用同一个 id,按 id 索引会让
// 两个调用共用同一个结果通道——先入的通道被覆盖,后一个调用从已关闭的空通道
// 读到零值(result=""、err=nil),结果被静默串到别的工具名下回填给模型。
// 调用在响应里的位置天然唯一,不依赖上游是否合规。
//
// 每个预取 goroutine 自己兜 panic:裸 panic 会掀翻整个进程;同时结果通道永远
// 收不到值,主循环会一直阻塞在 <-ch。panic 转成该次调用的工具错误返回。
//
// 只有「参数级权限判定直接放行」的工具才会预取:任何需要用户确认的调用
// 都必须回到主循环走确认流程,否则会出现「没问用户就已经执行」。
func prefetchReadOnly(host Host, actx context.Context, prefix, requestId string, round int, calls []ToolCall, cfg Config, disabled map[string]bool, offset int) map[int]chan prefetchResult {
	if len(calls) < 2 {
		return nil
	}
	out := make(map[int]chan prefetchResult)
	for i, tc := range calls {
		name := tc.Function.Name
		if !parallelSafeTool(name) || disabled[name] {
			break
		}
		tool, found := host.FindTool(name)
		if !found {
			break
		}
		argsRaw := json.RawMessage(tc.Function.Arguments)
		if len(argsRaw) == 0 || string(argsRaw) == "null" {
			argsRaw = json.RawMessage("{}")
		}
		// 权限不是「直接放行」就不预取(确认流程必须在主循环里走)
		if allowed, _, _ := toolPermission(host, tool, argsRaw, cfg, Workspace(actx)); !allowed {
			break
		}
		idx := offset + i
		callId := fmt.Sprintf("%s-%d-%d", prefix, round, idx)
		ch := make(chan prefetchResult, 1)
		out[idx] = ch
		go func(callId, name string, argsRaw json.RawMessage) {
			start := time.Now()
			var res string
			var err error
			func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("[panic] 只读工具预取 %s: %v\n%s", name, r, debug.Stack())
						err = fmt.Errorf("工具 %s 执行时内部崩溃: %v", name, r)
					}
				}()
				tctx, cancel := context.WithTimeout(actx, agentToolTime)
				defer cancel()
				tctx = context.WithValue(tctx, CallIdKey, callId)
				tctx = context.WithValue(tctx, RequestIdKey, requestId)
				// 预取阶段不发事件:tool_begin/tool_result 仍由主循环按序发出,
				// 否则并发 goroutine 直接 Emit 会让「开始/结束」穿插错乱。
				res, err = host.ExecuteTool(tctx, name, argsRaw)
			}()
			ch <- prefetchResult{result: res, err: err, ms: time.Since(start).Milliseconds()}
			close(ch)
		}(callId, name, argsRaw)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
