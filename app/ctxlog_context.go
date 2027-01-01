package main

import (
	"context"
	"time"

	"felix/agent"
	"felix/ctxlog"
)

/* ---------------- 上下文埋点(宿主侧) ----------------
 *
 * 与 agent/ctxlog_hooks.go 配套:引擎侧记「预算与调用」,宿主侧记
 * 「压缩与工具结果回填」——上下文消耗的两个最大来源。
 * 只记数值与计数,不记对话正文;埋点关闭时全部为空操作。
 */

// ctxLogCompact 记录一次压缩的量化结果(压缩前/后估算、覆盖条数、摘要状态、耗时)。
// 由 compactMessages 的 defer 调用,因此能拿到命名返回值(removed/coveredFront/summary)。
func ctxLogCompact(ctx context.Context, convId string, beforeTok, removed, coveredFront int, summary string, started time.Time) {
	if !ctxlog.Enabled() || removed <= 0 {
		return
	}
	// 压缩后体积无法从命名返回值里拿到(指针已在函数内改写),由调用方按 before 与预算比对,
	// 这里只记增量指标:移除条数、覆盖条数、摘要长度与耗时。
	ctxlog.Emit(convId, "compact", map[string]any{
		"reason":    agent.CompactReason(ctx),
		"before":    beforeTok,
		"removed":   removed,
		"covered":   coveredFront,
		"summaryOk": summary != "",
		"sumChars":  len([]rune(summary)),
		"ms":        time.Since(started).Milliseconds(),
	})
}

// ctxLogToolResult 记录一次工具结果回填的体积变化(原文 vs 实际进上下文)。
// cached 非空表示完整结果已落盘(回填里带路径),模型可按需 read 取回。
// ctx 为本次工具执行的上下文:压力与预览长度都按它算(不读包级全局量)。
func ctxLogToolResult(ctx context.Context, convId, tool string, rawChars, fedChars int, cachePath string, err error, started time.Time) {
	if !ctxlog.Enabled() {
		return
	}
	ratio := 0.0
	if rawChars > 0 {
		ratio = float64(fedChars) / float64(rawChars)
	}
	ctxlog.Emit(convId, "tool_result", map[string]any{
		"tool":     tool,
		"rawChars": rawChars,
		"fedChars": fedChars,
		"ratio":    ratio,
		"cached":   cachePath != "",
		"isErr":    err != nil,
		"pressure": agent.ContextPressureOf(ctx),
		"preview":  dynamicPreviewChars(ctx),
		"ms":       time.Since(started).Milliseconds(),
	})
}
