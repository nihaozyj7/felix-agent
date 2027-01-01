package agent

import (
	"context"
	"math"
)

/* ---------------- 上下文压力(供宿主决定工具结果预览长度) ----------------
 *
 * 工具结果是本轮上下文的最大消耗项:单条回填最多 4000 字符(≈4000 token),
 * 一次任务二十来次调用就能吃掉几万 token。固定长度的问题是「与预算脱钩」:
 * 上下文已经很紧张时仍按满额回填,宽松时又白白多留了没用的细节。
 *
 * 引擎每轮把「本轮消息估算 / 消息预算」压成 0~1 的压力值,经工具执行上下文
 * (actx)传给宿主,宿主据此在线性区间内缩放预览长度(见根包 dynamicPreviewChars)。
 * 压力 > 1 表示本轮已超出预算(压缩刚触发或压缩失败),取末档。
 *
 * 压力是「这一次运行、这一轮」的状态,不能放包级全局量:协同 agent 与验收会话
 * 是设计上并发跑在同一个进程里的,后写者会把别人的压力覆盖掉 —— 主对话上下文
 * 只用了 20%,一个跑到 95% 的协同 agent 就能把主对话这一轮的工具结果按最紧档
 * 截短(模型拿不到细节只能重跑工具)。所以它随 actx 走,各请求互不相干。
 */

type contextPressureKeyType struct{}

var contextPressureKey = contextPressureKeyType{}

// WithContextPressure 在 ctx 上标注本轮上下文压力(0~1,>1 视为 1,负值/NaN 视为 0)。
func WithContextPressure(ctx context.Context, v float64) context.Context {
	return context.WithValue(ctx, contextPressureKey, clampPressure(v))
}

// ContextPressureOf 读取 ctx 上的上下文压力(0~1)。未设置时为 0(视为宽松)。
func ContextPressureOf(ctx context.Context) float64 {
	if ctx == nil {
		return 0
	}
	v, _ := ctx.Value(contextPressureKey).(float64)
	return clampPressure(v)
}

// clampPressure 把压力规整到 [0,1]。
func clampPressure(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
