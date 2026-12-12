package agent

import "strings"

/* ---------------- 上下文超限识别(自救模式的判定依据) ----------------
 *
 * 估算器只能"猜"窗口占用:用户给模型填的上下文窗口可能偏大、网关可能悄悄裁剪、
 * 上游也可能按自己的口径计算(schema 包装、图片 token 等)。一旦估偏,就会出现
 * 「估算还没到阈值,模型却直接报上下文超限」——对话卡死,用户无从自救。
 *
 * 这里识别上游的超窗错误措辞,交给 loop.go 强制压缩后重试同一轮。
 * 注意先排除超时/取消:它们的文案同样含 "context"(context deadline exceeded),
 * 若被误判成超窗会去压缩一个根本没超限的上下文。
 */

// overflowExcludeMarkers 非超窗错误(超时/取消)的特征词,命中即不判超窗。
var overflowExcludeMarkers = []string{
	"deadline exceeded",
	"context canceled",
	"context cancelled",
}

// overflowMarkers 各家「输入超过上下文窗口」错误的常见措辞(小写比较)。
var overflowMarkers = []string{
	"context_length_exceeded",           // OpenAI / DeepSeek 错误码
	"maximum context length",            // OpenAI 兼容实现
	"context window",                    // "exceeds the context window"
	"too many tokens",                   // 常见网关文案
	"request too large",                 // 网关 413
	"prompt is too long",                // Anthropic
	"reduce the length of the messages", // OpenAI messages 版
	"input is too long",                 // 部分兼容实现
	"exceeds the maximum",               // "exceeds the maximum number of tokens"
}

// IsContextOverflowError 判断一次模型调用失败是否属于「输入超过上下文窗口」。
// 只做措辞识别,不做窗口推算;返回值只用于触发一次强制压缩重试。
func IsContextOverflowError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, m := range overflowExcludeMarkers {
		if strings.Contains(msg, m) {
			return false
		}
	}
	for _, m := range overflowMarkers {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}
