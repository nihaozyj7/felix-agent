package main

import (
	"strings"

	"felix/agent"
)

/* ---------------- 工具描述的精简 ----------------
 *
 * 上下文窗口紧张时(引擎经 agent.CompactToolSchemas 打开开关),把每个工具
 * description 截短到首句/首段,只保留「这个工具是干什么的」。
 * 名字与参数 schema 一律不动——模型仍能正常调用,只是少了冗长的使用说明
 * (那些说明在正常预算下仍会完整携带)。
 */

// compactToolDescChars 精简模式下工具描述保留的最大字符数
const compactToolDescChars = 240

// shortDescription 把工具描述截短:优先按首句(。.;;换行)切开,否则硬截断。
// 返回长度不超过 limit 个字符(硬截断时用 … 收尾)。
func shortDescription(desc string, limit int) string {
	r := []rune(desc)
	if len(r) <= limit {
		return desc
	}
	head := r[:limit]
	for i, c := range head {
		switch c {
		case '。', '.', ';', '；', '\n':
			if i > 0 {
				return strings.TrimSpace(string(head[:i+1]))
			}
		}
	}
	return strings.TrimSpace(string(head[:limit-1])) + "…"
}

// compactToolSchemas 按开关精简工具描述(未开启时原样返回,不做拷贝)。
func compactToolSchemas(tools []map[string]any) []map[string]any {
	if !agent.CompactToolSchemas() || len(tools) == 0 {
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
