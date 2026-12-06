package main

/* ================= ACP 客户端下发 MCP server 的接入测试 =================
 *
 * 覆盖:session/new 里的 mcpServers 被接进 MCP 管理器(工具出现在 schema 里、
 * 能真的调通)、三种传输的配置转换、非法条目逐条丢弃而不拖垮会话。
 */

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"felix/acp"
)

// newTestDesignStudioServer 起一个 streamable-http MCP server,只提供 preview_page。
func newTestDesignStudioServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := server.NewMCPServer("design-studio", "test", server.WithToolCapabilities(true))
	srv.AddTool(mcp.NewTool("preview_page",
		mcp.WithDescription("打开一个 HTML 预览"),
		mcp.WithString("path", mcp.Required(), mcp.Description("文件路径")),
	), func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("preview ok " + req.GetString("path", "")), nil
	})
	ts := httptest.NewServer(server.NewStreamableHTTPServer(srv))
	t.Cleanup(ts.Close)
	return ts
}

// schemaToolNames 取出当前对模型暴露的全部工具名。
func schemaToolNames(a *App) []string {
	var names []string
	for _, s := range a.mcpToolSchemas() {
		fn, ok := s["function"].(map[string]any)
		if !ok {
			continue
		}
		if n, _ := fn["name"].(string); n != "" {
			names = append(names, n)
		}
	}
	return names
}

// 客户端在 session/new 下发的 http 型 server:工具出现在 schema 里,且能调通。
func TestACPClientMCPServers(t *testing.T) {
	ts := newTestDesignStudioServer(t)
	host, app := newACPTestHost(t, "http://127.0.0.1:1", nil)
	client := newACPTestClient(t, host)
	project := t.TempDir()

	resp, _ := client.call(1, "session/new", map[string]any{
		"cwd": project,
		"mcpServers": []map[string]any{
			{"name": "design-studio", "type": "http", "url": ts.URL},
		},
	})
	if resp["error"] != nil {
		t.Fatalf("session/new 返回错误: %s", resp["error"])
	}

	want := mcpToolName("design-studio", "preview_page")
	found := false
	for _, n := range schemaToolNames(app) {
		if n == want {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("客户端下发的 server 工具未暴露给模型,现有工具: %v", schemaToolNames(app))
	}

	out, err := app.callMCPTool(context.Background(), want, json.RawMessage(`{"path":"a.html"}`))
	if err != nil {
		t.Fatalf("调用客户端下发的 MCP 工具失败: %v", err)
	}
	if !strings.Contains(out, "preview ok a.html") {
		t.Errorf("工具返回 = %q", out)
	}
}

// 未下发 mcpServers 时行为不变:不会有客户端 server 的工具。
func TestACPWithoutClientMCPServers(t *testing.T) {
	host, app := newACPTestHost(t, "http://127.0.0.1:1", nil)
	client := newACPTestClient(t, host)
	resp, _ := client.call(1, "session/new", map[string]any{"cwd": t.TempDir()})
	if resp["error"] != nil {
		t.Fatalf("session/new 返回错误: %s", resp["error"])
	}
	for _, n := range schemaToolNames(app) {
		if strings.HasPrefix(n, "mcp__design-studio__") {
			t.Errorf("没有下发 mcpServers 却出现了它的工具: %s", n)
		}
	}
}

// 三种传输的配置转换:stdio / http / sse;env 与 headers 都转成 map。
func TestACPMCPServerConfigs(t *testing.T) {
	got := acpMCPServerConfigs([]acp.MCPServer{
		{
			Name:    "local",
			Command: "node",
			Args:    []string{"server.js"},
			Env:     []acp.EnvVar{{Name: "PORT", Value: "9000"}, {Name: " ", Value: "x"}},
		},
		{Name: "remote", Type: "http", URL: "http://127.0.0.1:1234/mcp",
			Headers: []acp.EnvVar{{Name: "X-Token", Value: "t"}}},
		{Name: "events", Type: "sse", URL: "http://127.0.0.1:1234/sse"},
	})
	if len(got) != 3 {
		t.Fatalf("转换结果数量 = %d,期望 3: %+v", len(got), got)
	}
	if got[0].Type != "stdio" || got[0].Command != "node" || len(got[0].Args) != 1 {
		t.Errorf("stdio 型转换不符: %+v", got[0])
	}
	if got[0].Env["PORT"] != "9000" || len(got[0].Env) != 1 {
		t.Errorf("env 转换不符(空名应丢弃): %+v", got[0].Env)
	}
	for _, sc := range got {
		if !sc.Enabled {
			t.Errorf("%s 应默认启用", sc.Name)
		}
	}
	if got[1].URL != "http://127.0.0.1:1234/mcp" || got[1].Headers["X-Token"] != "t" {
		t.Errorf("http 型转换不符: %+v", got[1])
	}
	if got[2].Type != "sse" || got[2].URL != "http://127.0.0.1:1234/sse" {
		t.Errorf("sse 型转换不符: %+v", got[2])
	}
}

// 非法条目逐条丢弃,不影响合法条目。
func TestACPMCPServerConfigsDropsInvalid(t *testing.T) {
	got := acpMCPServerConfigs([]acp.MCPServer{
		{Name: "  "},                                       // 无名
		{Name: "no-command"},                               // stdio 缺 command
		{Name: "no-url", Type: "http"},                     // http 缺 url
		{Name: "weird", Type: "websocket", URL: "ws://x"},  // 不支持的传输
		{Name: "ok", Type: "http", URL: "http://127.0.0.1"}, // 唯一合法
	})
	if len(got) != 1 || got[0].Name != "ok" {
		t.Fatalf("应只保留合法条目, got %+v", got)
	}
}
