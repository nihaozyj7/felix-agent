package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/builtinmcp"
)

/* ================= 内置 MCP(DeepSeek 网页搜索)接入测试 ================= */

// newBuiltinTestApp 构造注入了内置 server 的 App(隔离 APPDATA)
func newBuiltinTestApp(t *testing.T) *App {
	t.Helper()
	isolateAppData(t)
	a := newTestApp(t)
	a.mcp.builtin = a.builtinMCPServer
	return a
}

// searchToolName 内置搜索工具的全名
func searchToolName() string { return mcpToolName(builtinmcp.DeepSeekName, "search") }

func TestMergeBuiltinServers(t *testing.T) {
	cases := []struct {
		name     string
		cfg      Settings
		wantHas  bool
		wantLen  int
		wantType string
	}{
		{name: "默认包含内置 server", cfg: defaultSettings(), wantHas: true, wantLen: 1, wantType: "builtin"},
		{
			name:    "关闭开关后不包含",
			cfg:     Settings{DisableBuiltinSearch: true},
			wantHas: false,
			wantLen: 0,
		},
		{
			name: "用户已配同名 server 时不重复添加",
			cfg: Settings{MCPServers: []MCPServerConfig{{
				Name: builtinmcp.DeepSeekName, Type: "http", URL: "http://x", Enabled: true,
			}}},
			wantHas:  true,
			wantLen:  1,
			wantType: "http",
		},
		{
			name: "用户其它 server 与内置并存",
			cfg: Settings{MCPServers: []MCPServerConfig{{
				Name: "other", Type: "stdio", Command: "x", Enabled: true,
			}}},
			wantHas: true,
			wantLen: 2,
		},
	}
	for _, c := range cases {
		got := mergeBuiltinServers(c.cfg)
		if len(got) != c.wantLen {
			t.Errorf("%s: 数量 = %d,期望 %d(%+v)", c.name, len(got), c.wantLen, got)
			continue
		}
		var found *MCPServerConfig
		for i := range got {
			if got[i].Name == builtinmcp.DeepSeekName {
				found = &got[i]
			}
		}
		if (found != nil) != c.wantHas {
			t.Errorf("%s: 是否含内置 = %v,期望 %v", c.name, found != nil, c.wantHas)
			continue
		}
		if c.wantType != "" && found.Type != c.wantType {
			t.Errorf("%s: 类型 = %q,期望 %q", c.name, found.Type, c.wantType)
		}
	}
}

// TestBuiltinSearchEndToEnd 走完整链路:RefreshMCP 连接内置 server → 工具出现在
// schema 列表且判定为只读 → callMCPTool 调通 → 结果全文回填(不落盘成预览)。
func TestBuiltinSearchEndToEnd(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"results":[{"rerank_score":2.1,"title":"内置搜索命中","url":"https://example.com/a","snippet":"摘要","summary":"长摘要文本","content":"","site_name":"Example","date":"2026-06-01T00:00:00+00:00","authority":3}]}`))
	}))
	defer srv.Close()

	a := newBuiltinTestApp(t)
	if err := a.SaveConfig(Settings{SearchBaseURL: srv.URL, SearchAPIKey: "sk-search"}); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}

	statuses := a.RefreshMCP()
	var ds *MCPStatus
	for i := range statuses {
		if statuses[i].Name == builtinmcp.DeepSeekName {
			ds = &statuses[i]
		}
	}
	if ds == nil {
		t.Fatalf("状态列表缺少内置 server: %+v", statuses)
	}
	if ds.Status != "connected" {
		t.Fatalf("内置 server 未连接: %+v", ds)
	}
	if ds.ToolCount != 1 || ds.Tools[0].RawName != "search" {
		t.Fatalf("工具列表异常: %+v", ds.Tools)
	}
	if !ds.Tools[0].ReadOnly {
		t.Error("search 应标记只读")
	}

	// 工具 schema 已注入
	var foundSchema bool
	for _, s := range a.mcpToolSchemas() {
		if fn, ok := s["function"].(map[string]any); ok && fn["name"] == searchToolName() {
			foundSchema = true
		}
	}
	if !foundSchema {
		t.Error("mcpToolSchemas 未包含内置搜索工具")
	}
	if !a.mcpToolReadOnly(searchToolName()) {
		t.Error("mcpToolReadOnly 应为 true")
	}
	if !isBuiltinMCPTool(searchToolName()) || isBuiltinMCPTool("mcp__other__search") {
		t.Error("isBuiltinMCPTool 判定异常")
	}

	out, err := a.callMCPTool(context.Background(), searchToolName(), []byte(`{"query":"DeepSeek","count":1}`))
	if err != nil {
		t.Fatalf("调用内置搜索失败: %v", err)
	}
	if gotAuth != "Bearer sk-search" {
		t.Errorf("请求未带上设置的搜索密钥: %q", gotAuth)
	}
	for _, want := range []string{"内置搜索命中", "https://example.com/a", "长摘要文本"} {
		if !strings.Contains(out, want) {
			t.Errorf("结果缺少 %q:\n%s", want, out)
		}
	}

	// 超过阈值:落盘成结果文件 + 头部预览(搜索/抓取结果以一次性消费为主)
	back, cachePath := a.feedResult("id-builtin-test", searchToolName(), []byte(`{"query":"DeepSeek"}`), strings.Repeat("x", toolCacheThreshold+500), nil)
	if cachePath == "" {
		t.Error("内置 MCP 工具的超阈值结果应落盘成结果文件")
	}
	if !strings.HasPrefix(back, "[结果已保存]") {
		t.Errorf("落盘后回填应为「已保存 + 预览」,实际前缀=%q", truncate(back, 20))
	}
	// 阈值内仍全文回填
	small := strings.Repeat("y", 100)
	if back, cachePath := a.feedResult("id-builtin-test", searchToolName(), []byte(`{"query":"DeepSeek"}`), small, nil); cachePath != "" || back != small {
		t.Errorf("阈值内的内置 MCP 结果应全文回填,实际 cachePath=%q", cachePath)
	}
}

// TestBuiltinSearchDisabled 关闭开关后不再暴露内置工具
func TestBuiltinSearchDisabled(t *testing.T) {
	a := newBuiltinTestApp(t)
	if err := a.SaveConfig(Settings{DisableBuiltinSearch: true, SearchAPIKey: "k"}); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	a.RefreshMCP()
	for _, s := range a.mcpToolSchemas() {
		if fn, ok := s["function"].(map[string]any); ok && fn["name"] == searchToolName() {
			t.Fatalf("关闭后仍暴露内置搜索工具: %+v", fn)
		}
	}
	if _, err := a.callMCPTool(context.Background(), searchToolName(), []byte(`{"query":"x"}`)); err == nil {
		t.Error("关闭后调用应报错")
	}
}

// TestSearchAPIKeyEncrypted 搜索密钥同样以 DPAPI 密文落盘
func TestSearchAPIKeyEncrypted(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	if err := a.SaveConfig(Settings{SearchAPIKey: "sk-plain"}); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(mustSettingsDir(t), settingsFile))
	if err != nil {
		t.Fatalf("读取 settings.json 失败: %v", err)
	}
	rawStr := string(raw)
	if strings.Contains(rawStr, "sk-plain") {
		t.Error("搜索密钥不应以明文落盘")
	}
	if !strings.Contains(rawStr, secretPrefix) {
		t.Errorf("settings.json 应含密文前缀,实际: %s", truncate(rawStr, 200))
	}
	if got := a.loadSettings().SearchAPIKey; got != "sk-plain" {
		t.Errorf("解密后密钥 = %q,期望 sk-plain", got)
	}
}

// builtinConn 取内置 server 当前连接(测试用)。
func builtinConn(a *App) *mcpConn {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	return a.mcp.conns[builtinmcp.DeepSeekName]
}

/* ================= R26:默认配置下内置搜索也必须连接 =================
 *
 * 内置 server 不登记在 settings.json 的 mcpServers 里,所以「用户启用了 ≥1 个
 * server 才 RefreshMCP」的条件在默认配置下恒为假:内置搜索整轮不可用,
 * 保活也不会 Ping/重连它。下面锁住三条路径:启动连接、后台保活、工具 schema。 */

// TestStartMCPOnStartupConnectsBuiltin 默认配置(无任何用户 MCP server)下启动即连接内置搜索。
func TestStartMCPOnStartupConnectsBuiltin(t *testing.T) {
	a := newBuiltinTestApp(t) // 默认设置:DisableBuiltinSearch=false、mcpServers 为空
	a.startMCPOnStartup()
	if conn := builtinConn(a); conn == nil || conn.status != "connected" {
		t.Fatalf("启动时未连接内置搜索: %+v", conn)
	}
	// 启动连接后工具 schema 必须覆盖到内置搜索
	var found bool
	for _, s := range a.mcpToolSchemas() {
		if fn, ok := s["function"].(map[string]any); ok && fn["name"] == searchToolName() {
			found = true
		}
	}
	if !found {
		t.Error("启动连接后 mcpToolSchemas 未包含内置搜索工具")
	}
}

// TestEnsureConnectionsCoversBuiltin 后台保活也遍历内置 server:未连接要拉起,关闭开关后不连接。
func TestEnsureConnectionsCoversBuiltin(t *testing.T) {
	a := newBuiltinTestApp(t)
	a.ensureConnections()
	if conn := builtinConn(a); conn == nil || conn.status != "connected" {
		t.Fatalf("保活未连接内置搜索: %+v", conn)
	}

	a2 := newBuiltinTestApp(t)
	if err := a2.SaveConfig(Settings{DisableBuiltinSearch: true}); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	a2.ensureConnections()
	if conn := builtinConn(a2); conn != nil {
		t.Fatalf("关闭内置搜索后保活不应连接: %+v", conn)
	}
}

