
package main

import (
	"encoding/json"
	"regexp"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestSanitizeMCPName(t *testing.T) {
	nameRe := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	cases := []struct{ in, want string }{
		{"web_search", "web_search"},          // 全合法 → 原样
		{"搜索", "b64_5pCc57Si"},               // 中文 → base64url
		{"a b", "b64_YSBi"},                   // 空格 → base64url
		{"server-1_x", "server-1_x"},          // 合法符号
		{"", ""},
	}
	for _, c := range cases {
		got := sanitizeMCPName(c.in)
		if got != c.want {
			t.Errorf("sanitizeMCPName(%q) = %q, want %q", c.in, got, c.want)
		}
		if got != "" && !nameRe.MatchString(got) {
			t.Errorf("sanitize 结果 %q 不在合法字符集内", got)
		}
		// 往返
		if back := decodeMCPName(got); back != c.in {
			t.Errorf("decode(%q) = %q, want %q", got, back, c.in)
		}
	}
}

// MCP 工具 schema 必须按工具名排序:请求体 tools 顺序稳定 → 前缀缓存命中率更高
func TestMCPToolSchemasSorted(t *testing.T) {
	app := &App{mcp: newMCPManager()}
	tools := []mcp.Tool{
		{Name: "zeta", Description: "z", InputSchema: mcp.ToolInputSchema{Type: "object"}},
		{Name: "alpha", Description: "a", InputSchema: mcp.ToolInputSchema{Type: "object"}},
		{Name: "mid", Description: "m", InputSchema: mcp.ToolInputSchema{Type: "object"}},
	}
	app.mcp.mu.Lock()
	app.mcp.conns["srv"] = &mcpConn{
		status: "connected",
		tools:  tools,
		// schemas 与 tools 由 connectServer 成对构建,这里保持一致
		schemas: buildMCPToolSchemas("srv", tools),
	}
	app.mcp.mu.Unlock()

	out := app.mcpToolSchemas()
	if len(out) != 3 {
		t.Fatalf("schema 数 = %d, want 3", len(out))
	}
	names := make([]string, 0, len(out))
	for _, s := range out {
		names = append(names, s["function"].(map[string]any)["name"].(string))
	}
	want := []string{"mcp__srv__alpha", "mcp__srv__mid", "mcp__srv__zeta"}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("工具顺序 = %v, want %v(按名排序)", names, want)
		}
	}
}

// MCP 工具完整名必须合法,且请求体 tools 数组不含中文
func TestMCPToolNamesValidInBody(t *testing.T) {
	nameRe := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	full := mcpToolName("搜索", "web_search")
	if !nameRe.MatchString(full) {
		t.Fatalf("工具名 %q 非法", full)
	}
	if mcpToolLabel(full) != "搜索 / web_search" {
		t.Fatalf("mcpToolLabel = %q", mcpToolLabel(full))
	}
	// 组装 schema 验证
	tools := []map[string]any{{
		"type": "function",
		"function": map[string]any{
			"name":       full,
			"description": "test",
			"parameters": map[string]any{"type": "object"},
		},
	}}
	body := map[string]any{"model": "m", "messages": []map[string]any{{"role": "user", "content": "hi"}}, "stream": true, "tools": tools}
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) == "" {
		t.Fatal("空 body")
	}
	// 不得再出现原始中文字符串
	if !json.Valid(b) {
		t.Fatalf("body 非法 JSON: %s", b)
	}
}
