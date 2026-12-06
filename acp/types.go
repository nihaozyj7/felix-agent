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

// MCPCapabilities agent 能否接入客户端下发的 MCP server。
// 协议里 stdio 型无需声明(command 拉起进程即可),这两个开关只针对远程传输:
// 客户端据它决定 session/new 的 mcpServers 里能不能放 http / sse 型。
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

// EnvVar MCP server 配置里的一个键值对(协议里 env / headers 的形式)。
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// MCPServer 客户端在 session/new 里下发的 MCP server(协议 McpServer 的联合体)。
// Type 为空等价于 stdio(用 Command/Args/Env);"http" / "sse" 用 URL/Headers。
type MCPServer struct {
	Name    string   `json:"name"`
	Type    string   `json:"type,omitempty"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Env     []EnvVar `json:"env,omitempty"`
	URL     string   `json:"url,omitempty"`
	Headers []EnvVar `json:"headers,omitempty"`
}

// NewSessionParams session/new 的请求参数。
// McpServers 是客户端随会话下发的 server:与 Felix 自己设置里的 server 合并使用
// (同名时以用户设置里的为准),不写入 settings.json。
type NewSessionParams struct {
	Cwd        string      `json:"cwd"`
	McpServers []MCPServer `json:"mcpServers,omitempty"`
}

// ModelInfo 一个可选模型(协议 ModelInfo)。
// Name 是展示名:本实现的模型就是「模型列表里的那个名字」,没有单独的别名。
type ModelInfo struct {
	ModelID     string `json:"modelId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// SessionModels 会话可用的模型集合(协议 SessionModelState)。
// CurrentModelID 是「这个会话现在用哪个」:同一 agent 的不同会话可以各用一个模型。
type SessionModels struct {
	AvailableModels []ModelInfo `json:"availableModels"`
	CurrentModelID  string      `json:"currentModelId"`
}

// NewSessionResult session/new 的响应。
// Models 省略表示本 agent 不提供模型选择(客户端据此决定要不要画模型下拉)。
type NewSessionResult struct {
	SessionID string         `json:"sessionId"`
	Models    *SessionModels `json:"models,omitempty"`
}

// SetModelParams session/set_model 的请求参数。
type SetModelParams struct {
	SessionID string `json:"sessionId"`
	ModelID   string `json:"modelId"`
}

// SetModelResult session/set_model 的响应:回新的集合,客户端不用自己拼。
type SetModelResult struct {
	Models SessionModels `json:"models"`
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
