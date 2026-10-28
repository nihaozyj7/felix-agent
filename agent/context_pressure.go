package agent

import (
	"math"
	"sync/atomic"
)

/* ---------------- 上下文压力(供宿主决定工具结果预览长度) ----------------
 *
 * 工具结果是本轮上下文的最大消耗项:单条回填最多 4000 字符(≈4000 token),
 * 一次任务二十来次调用就能吃掉几万 token。固定长度的问题是「与预算脱钩」:
 * 上下文已经很紧张时仍按满额回填,宽松时又白白多留了没用的细节。
 *
 * 引擎每轮把「本轮消息估算 / 消息预算」压成 0~1 的压力值暴露给宿主,
 * 宿主据此在线性区间内缩放预览长度(见根包 dynamicPreviewChars)。
 * 压力 > 1 表示本轮已超出预算(压缩刚触发或压缩失败),取末档。
 */

var contextPressureBits atomic.Uint64

// SetContextPressure 更新当前上下文压力(引擎每轮调用;0~1,>1 视为 1)。
func SetContextPressure(v float64) {
	if math.IsNaN(v) || v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	contextPressureBits.Store(math.Float64bits(v))
}

// ContextPressure 返回当前上下文压力(0~1)。未设置时为 0(视为宽松)。
func ContextPressure() float64 {
	v := math.Float64frombits(contextPressureBits.Load())
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// ResetContextPressure 清零压力(测试用)。
func ResetContextPressure() { contextPressureBits.Store(0) }
