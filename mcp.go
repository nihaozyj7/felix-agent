package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
)

/* ================= MCP:模型接入外部能力(接入入口,不内置任何 server) =================
 *
 * 用户通过设置界面配置 MCP server(stdio / http / sse 三种传输),应用作为
 * MCP 客户端连接 server,把其 tools/list 暴露的工具以 `mcp__<server>__<tool>`
 * 命名提供给模型(与 Claude Code / reasonix 命名一致)。
 * 安装/启用即授权:已连接 server 的全部工具直接执行,权限只由
 * 全局 permissionMode 与工作区所有权约束。
 */

type MCPToolInfo struct {
	Name        string `json:"name"`        // 全名 mcp__<server>__<tool>
	RawName     string `json:"rawName"`     // server 内的原始工具名
	Description string `json:"description"` // 描述
	ReadOnly    bool   `json:"readOnly"`    // 是否只读(来自 Annotations.ReadOnlyHint)
}

type MCPStatus struct {
	Name      string        `json:"name"`
	Type      string        `json:"type"`
	Enabled   bool          `json:"enabled"`
	Status    string        `json:"status"` // "disabled" | "connected" | "error"
	Error     string        `json:"error"`
	ToolCount int           `json:"toolCount"`
	Tools     []MCPToolInfo `json:"tools"`
}

type mcpConn struct {
	cfg    MCPServerConfig
	client client.MCPClient
	cancel context.CancelFunc
	status string
	err    string
	tools  []mcp.Tool
}

// mcpManager 管理全部已连接 server(单例挂在 App 上)
type mcpManager struct {
	mu    sync.Mutex
	conns map[string]*mcpConn
}

func newMCPManager() *mcpManager {
	return &mcpManager{conns: map[string]*mcpConn{}}
}

/* ---------------- 连接 / 重连 ---------------- */

// RefreshMCP 按当前设置连接/断开全部 MCP server,返回最新状态列表。
// 连接过程在锁外执行(每 server 最长 30s),不阻塞 agent 工具循环。
func (a *App) RefreshMCP() []MCPStatus {
	cfg := a.loadSettings()

	// 第一步:短锁对比配置,确定需要(重新)连接的 server,并摘除旧连接
	var toConnect []MCPServerConfig
	a.mcp.mu.Lock()
	enabled := map[string]bool{}
	for _, sc := range cfg.MCPServers {
		if name := strings.TrimSpace(sc.Name); name != "" {
			enabled[name] = sc.Enabled
		}
	}
	for _, sc := range cfg.MCPServers {
		name := strings.TrimSpace(sc.Name)
		if name == "" {
			continue
		}
		if !sc.Enabled {
			a.mcp.closeLocked(name)
			continue
		}
		if conn, ok := a.mcp.conns[name]; ok && reflect.DeepEqual(conn.cfg, sc) && conn.status == "connected" {
			continue // 配置未变且已连接 → 复用
		}
		a.mcp.closeLocked(name)
		toConnect = append(toConnect, sc)
	}
	// 清理设置中已删除的 server
	for name := range a.mcp.conns {
		if !enabled[name] {
			a.mcp.closeLocked(name)
		}
	}
	a.mcp.mu.Unlock()

	// 第二步:锁外逐个连接
	for _, sc := range toConnect {
		conn := a.mcp.connectServer(context.Background(), sc)
		a.mcp.mu.Lock()
		a.mcp.conns[strings.TrimSpace(sc.Name)] = conn
		a.mcp.mu.Unlock()
	}

	// 第三步:汇总状态
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	statuses := make([]MCPStatus, 0, len(cfg.MCPServers))
	for _, sc := range cfg.MCPServers {
		name := strings.TrimSpace(sc.Name)
		if name == "" {
			continue
		}
		if !sc.Enabled {
			statuses = append(statuses, MCPStatus{Name: name, Type: sc.Type, Enabled: false, Status: "disabled"})
			continue
		}
		if conn, ok := a.mcp.conns[name]; ok {
			statuses = append(statuses, a.mcp.connStatusLocked(conn))
		} else {
			statuses = append(statuses, MCPStatus{Name: name, Type: sc.Type, Enabled: true, Status: "connecting"})
		}
	}
	return statuses
}

// MCPStatusList 只读返回当前连接状态(不重连)
func (a *App) MCPStatusList() []MCPStatus {
	cfg := a.loadSettings()
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	statuses := make([]MCPStatus, 0, len(cfg.MCPServers))
	for _, sc := range cfg.MCPServers {
		if conn, ok := a.mcp.conns[strings.TrimSpace(sc.Name)]; ok {
			statuses = append(statuses, a.mcp.connStatusLocked(conn))
		} else {
			statuses = append(statuses, MCPStatus{Name: sc.Name, Type: sc.Type, Enabled: sc.Enabled, Status: "disabled"})
		}
	}
	return statuses
}

func (m *mcpManager) closeLocked(name string) {
	if conn, ok := m.conns[name]; ok {
		if conn.cancel != nil {
			conn.cancel()
		}
		delete(m.conns, name)
	}
}

func (m *mcpManager) connStatusLocked(conn *mcpConn) MCPStatus {
	st := MCPStatus{
		Name: conn.cfg.Name, Type: conn.cfg.Type, Enabled: true,
		Status: conn.status, Error: conn.err, ToolCount: len(conn.tools),
	}
	for _, t := range conn.tools {
		st.Tools = append(st.Tools, MCPToolInfo{
			Name:        "mcp__" + conn.cfg.Name + "__" + t.Name,
			RawName:     t.Name,
			Description: t.Description,
			ReadOnly:    toolReadOnlyHint(t),
		})
	}
	return st
}

// connectServer 建立并初始化连接(tools/list 收集工具);失败记录错误不中断。
// 不操作 manager 的 map(由调用方在锁外连接后合并),内部自带超时 context。
func (m *mcpManager) connectServer(parent context.Context, sc MCPServerConfig) *mcpConn {
	conn := &mcpConn{cfg: sc, status: "connecting"}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	conn.cancel = cancel

	var c client.MCPClient
	var err error
	switch strings.ToLower(sc.Type) {
	case "http", "streamable-http":
		var opts []transport.StreamableHTTPCOption
		if len(sc.Headers) > 0 {
			opts = append(opts, transport.WithHTTPHeaders(sc.Headers))
		}
		c, err = client.NewStreamableHttpClient(sc.URL, opts...)
	case "sse":
		var opts []transport.ClientOption
		if len(sc.Headers) > 0 {
			opts = append(opts, transport.WithHeaders(sc.Headers))
		}
		c, err = client.NewSSEMCPClient(sc.URL, opts...)
	default: // stdio
		var env []string
		for k, v := range sc.Env {
			env = append(env, k+"="+v)
		}
		c, err = client.NewStdioMCPClient(sc.Command, env, sc.Args...)
	}
	if err == nil {
		_, err = c.Initialize(ctx, mcp.InitializeRequest{
			Params: mcp.InitializeParams{
				ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
				Capabilities:    mcp.ClientCapabilities{},
				ClientInfo:      mcp.Implementation{Name: "nyaachat", Version: "0.1.0"},
			},
		})
	}
	if err == nil {
		listReq := mcp.ListToolsRequest{PaginatedRequest: mcp.PaginatedRequest{Request: mcp.Request{Params: mcp.RequestParams{}}}}
		res, lerr := c.ListTools(ctx, listReq)
		if lerr != nil {
			err = lerr
		} else {
			conn.tools = res.Tools
		}
	}
	if err != nil {
		conn.status = "error"
		conn.err = truncate(err.Error(), 300)
		if conn.cancel != nil {
			conn.cancel()
			conn.cancel = nil
		}
		return conn
	}
	conn.status = "connected"
	conn.client = c
	return conn
}

// toolReadOnlyHint 解析 MCP 工具的只读提示(Annotations.ReadOnlyHint)
func toolReadOnlyHint(t mcp.Tool) bool {
	if t.Annotations.ReadOnlyHint != nil {
		return *t.Annotations.ReadOnlyHint
	}
	return false
}

/* ---------------- 供 agent 引擎使用 ---------------- */

// mcpToolSchemas 返回全部已连接 MCP 工具的 OpenAI function schema
func (a *App) mcpToolSchemas() []map[string]any {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	var out []map[string]any
	for name, conn := range a.mcp.conns {
		if conn.status != "connected" {
			continue
		}
		for _, t := range conn.tools {
			var params map[string]any
			if len(t.InputSchema.Properties) > 0 || t.InputSchema.Type != "" {
				b, _ := json.Marshal(t.InputSchema)
				_ = json.Unmarshal(b, &params)
			}
			if params == nil {
				params = map[string]any{"type": "object"}
			}
			full := "mcp__" + name + "__" + t.Name
			desc := t.Description
			if desc == "" {
				desc = "MCP 工具(server: " + name + ")"
			}
			out = append(out, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        full,
					"description": desc,
					"parameters":  params,
				},
			})
		}
	}
	return out
}

// isMCPTool 判断工具名是否 MCP 工具
func isMCPTool(name string) bool {
	return strings.HasPrefix(name, "mcp__")
}

// mcpToolReadOnly 查询 MCP 工具是否标记只读
func (a *App) mcpToolReadOnly(name string) bool {
	parts := strings.SplitN(name, "__", 3)
	if len(parts) != 3 {
		return false
	}
	a.mcp.mu.Lock()
	conn, ok := a.mcp.conns[parts[1]]
	a.mcp.mu.Unlock()
	if !ok {
		return false
	}
	for _, t := range conn.tools {
		if t.Name == parts[2] {
			return toolReadOnlyHint(t)
		}
	}
	return false
}

// callMCPTool 调用 MCP server 上的工具
func (a *App) callMCPTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	parts := strings.SplitN(name, "__", 3)
	if len(parts) != 3 {
		return "", fmt.Errorf("非法 MCP 工具名: %s", name)
	}
	server, tool := parts[1], parts[2]

	a.mcp.mu.Lock()
	conn, ok := a.mcp.conns[server]
	a.mcp.mu.Unlock()
	if !ok || conn.status != "connected" {
		return "", fmt.Errorf("MCP server %q 未连接", server)
	}
	var argsMap map[string]any
	if err := json.Unmarshal(args, &argsMap); err != nil {
		argsMap = map[string]any{}
	}
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	res, err := conn.client.CallTool(callCtx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: tool, Arguments: argsMap},
	})
	if err != nil {
		return "", fmt.Errorf("MCP 调用失败(%s/%s): %v", server, tool, err)
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			sb.WriteString(tc.Text)
			sb.WriteString("\n")
		} else if ic, ok := c.(mcp.ImageContent); ok {
			sb.WriteString(fmt.Sprintf("[图片 %s, %d bytes base64]", ic.MIMEType, len(ic.Data)))
			sb.WriteString("\n")
		}
	}
	text := strings.TrimSpace(sb.String())
	if text == "" {
		if res.StructuredContent != nil {
			b, _ := json.Marshal(res.StructuredContent)
			text = string(b)
		}
	}
	if res.IsError {
		if text == "" {
			text = "MCP 工具执行失败(无返回内容)"
		}
		return text, fmt.Errorf("%s", truncate(text, 500))
	}
	if text == "" {
		text = "(无内容返回)"
	}
	return truncate(text, 20000), nil
}
