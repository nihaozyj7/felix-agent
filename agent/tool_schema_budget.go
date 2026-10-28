package agent

import "sync/atomic"

/* ---------------- 工具 schema 的固定开销治理 ----------------
 *
 * 工具 schema 每轮请求都会整份携带,是「与对话内容无关但必然占用窗口」的固定开销。
 * MCP server 一多,这部分可能吃掉窗口的十几到几十个百分点,压缩再狠也压不掉它,
 * 只会把留给对话的预算越挤越小(表现为「刚压缩完又立刻超阈值」)。
 *
 * 处理方式:引擎在组装请求前估算 schema 的固定开销,超过窗口的
 * schemaCompactPermille‰ 时,打开「精简描述」开关并重新向宿主取一次 schema
 * (宿主把每个工具的 description 截短,保留名字与参数结构,工具仍可正常调用)。
 * 开关是包级原子量:引擎在每次请求开始时显式设置,不依赖上一次请求的残留状态。
 */

// schemaCompactPermille 工具 schema 固定开销超过上下文窗口的该千分比时开启精简(120‰ = 12%)
const schemaCompactPermille = 120

// schemaCompactBits 精简描述开关(1 = 开启)
var schemaCompactBits atomic.Bool

// SetCompactToolSchemas 设置是否精简工具描述(宿主在组装 schema 时读取)。
func SetCompactToolSchemas(v bool) { schemaCompactBits.Store(v) }

// CompactToolSchemas 返回当前是否精简工具描述。
func CompactToolSchemas() bool { return schemaCompactBits.Load() }

// schemaNeedsCompact 判断工具 schema 的固定开销是否已大到需要精简。
// ctxLimit 为模型上下文窗口;估算按 EstimateToolSchemasTokens 的口径。
func schemaNeedsCompact(tools []map[string]any, ctxLimit int) bool {
	if ctxLimit <= 0 || len(tools) == 0 {
		return false
	}
	return EstimateToolSchemasTokens(tools)*1000 > ctxLimit*schemaCompactPermille
}
