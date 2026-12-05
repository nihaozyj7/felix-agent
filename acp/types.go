package acp

import "encoding/json"

/* ================= ACP v1 协议类型 =================
 *
 * 只包含本实现真正会发送或解析的字段(协议是开放对象,多出的字段忽略即可)。
 * 字段名严格按协议 schema 的驼峰/短横线写法:客户端按这些 key 取值,
 * 拼错不会报错,只会静默显示不出来。
 */

// Implementation 对端身份(initialize 的 clientInfo / agentInfo)。
type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

// PromptCapabilities agent 接受哪几类 prompt 内容(本实现只接受文本 + 文件链接)。
type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

// MCPCapabilities agent 能否接入客户端下发的 MCP server(本实现不用,全 false)。
type MCPCapabilities struct {
	HTTP bool `json:"http"`
	SSE  bool `json:"sse"`
}

// AgentCapabilities agent 能力声明。
type AgentCapabilities struct {
	LoadSession        bool               `json:"loadSession"`
	PromptCapabilities PromptCapabilities `json:"promptCapabilities"`
	MCPCapabilities    MCPCapabilities    `json:"mcpCapabilities"`
}

// InitializeResult initialize 的响应。
type InitializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         Implementation    `json:"agentInfo"`
	AuthMethods       []any             `json:"authMethods"`
}

// InitializeParams initialize 的请求参数(只取需要的字段)。
type InitializeParams struct {
	ProtocolVersion    int             `json:"protocolVersion"`
	ClientCapabilities json.RawMessage `json:"clientCapabilities,omitempty"`
	ClientInfo         *Implementation `json:"clientInfo,omitempty"`
}

// NewSessionParams session/new 的请求参数。
// MCP servers 由 Felix 自己的设置决定,客户端下发的一律忽略。
type NewSessionParams struct {
	Cwd        string            `json:"cwd"`
	McpServers []json.RawMessage `json:"mcpServers,omitempty"`
}

// NewSessionResult session/new 的响应。
type NewSessionResult struct {
	SessionID string `json:"sessionId"`
}

// CancelParams session/cancel 通知参数。
type CancelParams struct {
	SessionID string `json:"sessionId"`
}

// PromptResult session/prompt 的响应。
type PromptResult struct {
	StopReason string `json:"stopReason"`
}

// StopReason 一轮请求的结束原因。协议里只有这五种,没有「出错」这一种:
// 失败要以正文形式告知用户(见根包 acp_bridge.go),stopReason 仍是 end_turn。
const (
	StopEndTurn         = "end_turn"
	StopMaxTokens       = "max_tokens"
	StopMaxTurnRequests = "max_turn_requests"
	StopRefusal         = "refusal"
	StopCancelled       = "cancelled"
)

/* ---------------- prompt 内容块(客户端 → agent) ---------------- */

// contentBlock prompt 数组里的一项。只区分我们支持的两类:
// text(text)与 resource_link(uri 指向本地文件)。
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	URI  string `json:"uri,omitempty"`
	Name string `json:"name,omitempty"`
}

/* ---------------- session/update 载荷(agent → 客户端) ---------------- */

// session/update 的 sessionUpdate 取值(本实现只发前五个)。
const (
	UpdateUserMessageChunk = "user_message_chunk"
	UpdateAgentMessage     = "agent_message_chunk"
	UpdateAgentThought     = "agent_thought_chunk"
	UpdateToolCall         = "tool_call"
	UpdateToolCallUpdate   = "tool_call_update"
)

// TextContent 一段文本内容(消息增量 / 工具产出的最小单位)。
type TextContent struct {
	Type string `json:"type"` // 固定 "text"
	Text string `json:"text"`
}

// MessageChunk agent_message_chunk / agent_thought_chunk 的载荷。
type MessageChunk struct {
	SessionUpdate string      `json:"sessionUpdate"`
	MessageID     string      `json:"messageId,omitempty"`
	Content       TextContent `json:"content"`
}

// ToolCallStatus 工具调用状态。
const (
	ToolStatusPending    = "pending"
	ToolStatusInProgress = "in_progress"
	ToolStatusCompleted  = "completed"
	ToolStatusFailed     = "failed"
)

// ToolKind 工具类别(客户端据此选图标与展示方式,不影响执行)。
const (
	ToolKindRead    = "read"
	ToolKindEdit    = "edit"
	ToolKindDelete  = "delete"
	ToolKindMove    = "move"
	ToolKindSearch  = "search"
	ToolKindExecute = "execute"
	ToolKindThink   = "think"
	ToolKindFetch   = "fetch"
	ToolKindOther   = "other"
)

// ToolCallContent 工具产出的一项内容(这里只发文本)。
type ToolCallContent struct {
	Type    string      `json:"type"` // 固定 "content"
	Content TextContent `json:"content"`
}

// ToolCallLocation 工具影响的文件位置(编辑器据此跳转)。
type ToolCallLocation struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

// ToolCallUpdate 既是 tool_call(初次上报)也是 tool_call_update(状态/产出变更)的载荷:
// 两者字段集合相同,差别只在 sessionUpdate 取值与「除 toolCallId 外都可省略」。
type ToolCallUpdate struct {
	SessionUpdate string             `json:"sessionUpdate"`
	ToolCallID    string             `json:"toolCallId"`
	Title         string             `json:"title,omitempty"`
	Name          string             `json:"name,omitempty"`
	Kind          string             `json:"kind,omitempty"`
	Status        string             `json:"status,omitempty"`
	Content       []ToolCallContent  `json:"content,omitempty"`
	Locations     []ToolCallLocation `json:"locations,omitempty"`
	RawInput      json.RawMessage    `json:"rawInput,omitempty"`
	RawOutput     json.RawMessage    `json:"rawOutput,omitempty"`
}

/* ---------------- session/request_permission(agent → 客户端) ---------------- */

// PermissionOptionKind 选项性质提示(客户端按此决定 UI,agent 按 kind 解释用户意图)。
const (
	PermAllowOnce    = "allow_once"
	PermAllowAlways  = "allow_always"
	PermRejectOnce   = "reject_once"
	PermRejectAlways = "reject_always"
)

// PermissionOption 一个可选答案。
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// RequestPermissionParams session/request_permission 的请求参数。
type RequestPermissionParams struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCallUpdate     `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

// permissionOutcome 用户的选择结果:cancelled 或 selected + optionId。
type permissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type requestPermissionResult struct {
	Outcome permissionOutcome `json:"outcome"`
}
