package main

import (
	"strings"
	"unicode"
)

/* ---------------- 工具描述的精简 ----------------
 *
 * 上下文窗口紧张时(引擎判定后把 compact=true 显式传进 ToolSchemas,见
 * agent.SchemaNeedsCompact),把每个工具 description 在预算内尽量保留完整句子。
 * 名字与参数 schema 一律不动——模型仍能正常调用,只是少了冗长的使用说明
 * (那些说明在正常预算下仍会完整携带)。
 * 档位走参数而不读包级开关:并发跑的协同 agent / 验收会话窗口不同,
 * 各自拿到自己的档位,工具描述不会在请求之间翻面(那会让 cache 整段失配)。
 */

// compactToolDescChars 精简模式下工具描述保留的最大字符数
const compactToolDescChars = 240

// shortDescription 把工具描述截短:优先按预算内最后一个句界切开,否则硬截断。
// 返回长度不超过 limit 个字符(硬截断时用 … 收尾)。
func shortDescription(desc string, limit int) string {
	if limit <= 0 {
		return ""
	}
	r := []rune(desc)
	if len(r) <= limit {
		return desc
	}
	head := r[:limit]
	for i := limit - 1; i > 0; i-- {
		if head[i] == '.' && !unicode.IsSpace(r[i+1]) {
			continue
		}
		switch head[i] {
		case '。', '.', ';', '；', '\n':
			if part := strings.TrimSpace(string(head[:i+1])); part != "" {
				return part
			}
		}
	}
	return strings.TrimSpace(string(head[:limit-1])) + "…"
}

// compactToolSchemas 按 compact 档位精简工具描述(未开启时原样返回,不做拷贝)。
// 档位由调用方(引擎判定后)显式传入,不读任何跨请求状态。
func compactToolSchemas(tools []map[string]any, compact bool) []map[string]any {
	if !compact || len(tools) == 0 {
		return tools
	}
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		fn, ok := t["function"].(map[string]any)
		if !ok {
			out = append(out, t)
			continue
		}
		desc, _ := fn["description"].(string)
		if len([]rune(desc)) <= compactToolDescChars {
			out = append(out, t)
			continue
		}
		cloneFn := make(map[string]any, len(fn))
		for k, v := range fn {
			cloneFn[k] = v
		}
		cloneFn["description"] = shortDescription(desc, compactToolDescChars)
		clone := make(map[string]any, len(t))
		for k, v := range t {
			clone[k] = v
		}
		clone["function"] = cloneFn
		out = append(out, clone)
	}
	return out
}
