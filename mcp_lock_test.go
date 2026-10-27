package main

import (
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

/* ================= MCP 工具 schema 缓存与锁粒度 ================= */

func TestBuildMCPToolSchemas(t *testing.T) {
	tools := []mcp.Tool{
		{
			Name:        "search",
			Description: "搜索文档",
			InputSchema: mcp.ToolInputSchema{
				Type:       "object",
				Properties: map[string]any{"q": map[string]any{"type": "string"}},
			},
		},
		{Name: "noargs"},
	}
	out := buildMCPToolSchemas("my server", tools)
	if len(out) != 2 {
		t.Fatalf("schema 数量 = %d, 期望 2", len(out))
	}

	fn := out[0]["function"].(map[string]any)
	name := fn["name"].(string)
	// server 名含空格 → sanitize 成 b64_,工具名合法则原样
	if name != mcpToolName("my server", "search") || !hasB64Server(name) {
		t.Fatalf("工具名 = %q, 期望 mcp__b64_...__search", name)
	}
	if fn["description"] != "搜索文档" {
		t.Fatalf("description = %v", fn["description"])
	}
	params := fn["parameters"].(map[string]any)
	if params["type"] != "object" {
		t.Fatalf("parameters.type = %v", params["type"])
	}

	// 无输入 schema 的工具:parameters 兜底 {"type":"object"},描述兜底
	fn2 := out[1]["function"].(map[string]any)
	p2 := fn2["parameters"].(map[string]any)
	if len(p2) != 1 || p2["type"] != "object" {
		t.Fatalf("空 schema 兜底错误: %v", p2)
	}
	if fn2["description"] != "MCP 工具(server: my server)" {
		t.Fatalf("描述兜底错误: %v", fn2["description"])
	}
}

func hasB64Server(full string) bool {
	return len(full) > 6 && full[:6] == "mcp__b" // mcp__b64_
}

func TestMCPToolSchemasSkipsDisconnectedAndSorts(t *testing.T) {
	a := &App{mcp: newMCPManager()}
	a.mcp.conns["zeta"] = &mcpConn{
		cfg:     MCPServerConfig{Name: "zeta"},
		status:  "connected",
		schemas: buildMCPToolSchemas("zeta", []mcp.Tool{{Name: "bz"}, {Name: "az"}}),
	}
	a.mcp.conns["alpha"] = &mcpConn{
		cfg:     MCPServerConfig{Name: "alpha"},
		status:  "connected",
		schemas: buildMCPToolSchemas("alpha", []mcp.Tool{{Name: "tool"}}),
	}
	// 未连接/出错的 server 不应出现在 schema 里
	a.mcp.conns["broken"] = &mcpConn{cfg: MCPServerConfig{Name: "broken"}, status: "error"}

	out := a.mcpToolSchemas()
	if len(out) != 3 {
		t.Fatalf("schema 数量 = %d, 期望 3", len(out))
	}
	var names []string
	for _, s := range out {
		names = append(names, s["function"].(map[string]any)["name"].(string))
	}
	want := []string{"mcp__alpha__tool", "mcp__zeta__az", "mcp__zeta__bz"}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("排序结果 = %v, 期望 %v", names, want)
		}
	}
}
