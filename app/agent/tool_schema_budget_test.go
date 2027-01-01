package agent

import (
	"strings"
	"testing"
)

// bigSchema 构造一份描述很长的工具 schema。
func bigSchema(n, descChars int) []map[string]any {
	out := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        "tool_a",
				"description": strings.Repeat("描", descChars),
				"parameters":  map[string]any{"type": "object"},
			},
		})
	}
	return out
}

// TestSchemaNeedsCompact 固定开销过大时才要求精简。
func TestSchemaNeedsCompact(t *testing.T) {
	tools := bigSchema(10, 2000) // 约 20000 token
	cases := []struct {
		name     string
		tools    []map[string]any
		ctxLimit int
		want     bool
	}{
		{"窗口充足不精简", tools, 200000, false},
		{"窗口紧张要精简", tools, 128000, true},
		{"未传窗口不精简", tools, 0, false},
		{"无工具不精简", nil, 128000, false},
	}
	for _, c := range cases {
		if got := SchemaNeedsCompact(c.tools, c.ctxLimit); got != c.want {
			t.Errorf("%s: SchemaNeedsCompact = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestSchemaNeedsCompactIsPure 同一组输入反复判定结果不变、无跨请求状态:
// 精简档位是局部决定,不能像旧包级开关那样被另一个窗口/请求的判定残留影响。
func TestSchemaNeedsCompactIsPure(t *testing.T) {
	tools := bigSchema(10, 2000)
	for i := 0; i < 3; i++ {
		if SchemaNeedsCompact(tools, 128000) != true {
			t.Fatal("小窗口应判定精简")
		}
		if SchemaNeedsCompact(tools, 400000) != false {
			t.Fatal("大窗口不应判定精简")
		}
	}
}
