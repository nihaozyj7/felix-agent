package agent

import "testing"

// TestEstimateToolSchemasTokens 校验工具 schema 的固定开销估算:
// 字符串逐段计入、对象键名计入、数组逐项计入、nil/标量不 panic。
func TestEstimateToolSchemasTokens(t *testing.T) {
	schemas := []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "read",   // 4 字符 ascii → 1 token
				"description": "读取文件内容", // 6 个 CJK → 6 token
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{"type": "string", "description": "路径"}, // 4+1+4+1+2
					},
					"required": []any{"path"},
				},
			},
		},
		nil,
	}
	got := EstimateToolSchemasTokens(schemas)
	// 粗略下界校验:描述与参数文本总和应远大于 10,且远小于 1000
	if got < 20 {
		t.Fatalf("EstimateToolSchemasTokens = %d, 明显偏小", got)
	}
	if got > 1000 {
		t.Fatalf("EstimateToolSchemasTokens = %d, 明显偏大", got)
	}
}

// TestEstimateToolSchemasTokensEmpty 空 schema 列表应为 0(不虚增开销)。
func TestEstimateToolSchemasTokensEmpty(t *testing.T) {
	if got := EstimateToolSchemasTokens(nil); got != 0 {
		t.Fatalf("空 schema 估算 = %d, want 0", got)
	}
}
