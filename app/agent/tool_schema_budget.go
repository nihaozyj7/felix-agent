package agent

/* ---------------- 工具 schema 的固定开销治理 ----------------
 *
 * 工具 schema 每轮请求都会整份携带,是「与对话内容无关但必然占用窗口」的固定开销。
 * MCP server 一多,这部分可能吃掉窗口的十几到几十个百分点,压缩再狠也压不掉它,
 * 只会把留给对话的预算越挤越小(表现为「刚压缩完又立刻超阈值」)。
 *
 * 处理方式:引擎在组装请求前估算 schema 的固定开销,超过窗口的
 * schemaCompactPermille‰ 时,判定「本请求要精简描述」,并把它作为参数显式传给
 * host.ToolSchemas(disabled, model, compact)(宿主把每个工具的 description 截短,
 * 保留名字与参数结构,工具仍可正常调用)。
 *
 * 精简档位是**这一次请求、这个模型**的局部决定:不放包级开关 —— 并发跑的
 * 协同 agent / 验收会话窗口各不相同,包级开关会被后写者覆盖,工具描述在请求间
 * 来回翻面(每次都让 prompt cache 从工具区之后整段失配),也会把一个 agent 的
 * 窗口判定错用到另一个对话上。
 */

// schemaCompactPermille 工具 schema 固定开销超过上下文窗口的该千分比时开启精简(120‰ = 12%)
const schemaCompactPermille = 120

// SchemaNeedsCompact 判断工具 schema 的固定开销是否已大到需要精简。
// ctxLimit 为模型上下文窗口;估算按 EstimateToolSchemasTokens 的口径。
// 纯函数,只看传入的 schema 与窗口,不含任何跨请求状态。
func SchemaNeedsCompact(tools []map[string]any, ctxLimit int) bool {
	if ctxLimit <= 0 || len(tools) == 0 {
		return false
	}
	return EstimateToolSchemasTokens(tools)*1000 > ctxLimit*schemaCompactPermille
}
