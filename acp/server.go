package acp

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/url"
	"strings"
)

/* ================= 协议方法分发 ================= */

// Client 客户端(编辑器一侧)提供给 agent 的能力。
type Client interface {
	// Update 推送一条 session/update 通知(update 为 MessageChunk / ToolCallUpdate 等)。
	Update(sessionID string, update any) error
	// RequestPermission 请求用户对一次工具调用表态;返回被选中的 optionId。
	// 对端不支持该方法时返回值的 err 满足 IsMethodNotFound;用户取消本轮时返回 ErrCancelled。
	RequestPermission(ctx context.Context, params RequestPermissionParams) (optionID string, err error)
}

// Agent agent 侧的实现:一轮对话怎么做、会话怎么落盘。
// 协议层对它唯一的要求是 Prompt 阻塞到本轮结束并给出 stopReason。
type Agent interface {
	// NewSession 创建一个会话(cwd 是客户端打开的项目目录),返回会话 id。
	NewSession(ctx context.Context, params NewSessionParams) (sessionID string, err error)
	// Prompt 处理一轮用户输入,过程中的输出经 c.Update 推送;返回 stopReason。
	Prompt(ctx context.Context, params PromptRequest, c Client) (stopReason string, err error)
	// Cancel 取消该会话正在处理的一轮请求(session/cancel 通知)。
	Cancel(sessionID string)
	// Models 返回该会话可选的模型与当前选中项。AvailableModels 为空表示
	// 本 agent 不提供模型选择(协议里 models 字段就省略,客户端不画下拉)。
	Models(ctx context.Context, sessionID string) (SessionModels, error)
	// SetModel 切换该会话使用的模型,返回切换后的集合。
	// modelID 不在可选集合里时返回错误(不静默换成别的:用户点了 A 却用 B 更糟)。
	SetModel(ctx context.Context, sessionID, modelID string) (SessionModels, error)
}

// PromptRequest 归一后的用户输入:文本 + 附件路径。
// 协议层已经把内容块拆好,agent 侧不用再关心 ACP 的消息结构。
type PromptRequest struct {
	SessionID string
	Text      string
	Files     []string // resource_link 指向的本地文件路径
}

// Server ACP 服务端:把 JSON-RPC 方法映射到 Agent,并把 Agent 的输出写成协议通知。
type Server struct {
	conn  *conn
	agent Agent
	info  Implementation
}

// Serve 用给定的读写流跑一条 ACP 连接(通常 os.Stdin / os.Stdout),阻塞到对端关闭。
func Serve(ctx context.Context, r io.Reader, w io.Writer, agent Agent, info Implementation) error {
	if info.Name == "" {
		info.Name = "agent"
	}
	if info.Version == "" {
		info.Version = "0"
	}
	s := &Server{conn: newConn(r, w), agent: agent, info: info}
	s.conn.handler = s.handle
	s.conn.notify = s.handleNotify
	// 连接级 ctx:对端关闭输入时取消,在跑的请求据此收尾
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	return s.conn.serve(ctx, cancel)
}

// handle 处理客户端请求。
func (s *Server) handle(ctx context.Context, method string, params json.RawMessage) (any, *RPCError) {
	switch method {
	case "initialize":
		// 版本协商:只支持 v1。客户端报的也是 v1 就回 v1;报其它版本时回本实现的
		// 最高版本,由客户端决定是否继续(见协议 initialization#version-negotiation)。
		return InitializeResult{
			ProtocolVersion: ProtocolVersion,
			AgentCapabilities: AgentCapabilities{
				// 不实现 session/load、session/resume、authenticate
				LoadSession: false,
				// 不接受客户端内联的图片/音频/富资源,只收 text + resource_link
				PromptCapabilities: PromptCapabilities{},
				// 接客户端下发的 MCP server(stdio 无需声明;这里声明两种远程传输)
				MCPCapabilities: MCPCapabilities{HTTP: true, SSE: true},
			},
			AgentInfo:   s.info,
			AuthMethods: []any{},
		}, nil

	case "session/new":
		var p NewSessionParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/new 参数解析失败: " + err.Error()}
		}
		if strings.TrimSpace(p.Cwd) == "" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/new 缺少 cwd"}
		}
		id, err := s.agent.NewSession(ctx, p)
		if err != nil {
			return nil, &RPCError{Code: CodeInternalError, Message: err.Error()}
		}
		res := NewSessionResult{SessionID: id}
		// 模型集合只是「让客户端画个下拉」,取不到不该让建会话失败:
		// 记日志并省略 models,客户端按「本 agent 不提供模型选择」处理。
		if m, err := s.agent.Models(ctx, id); err != nil {
			log.Printf("ACP session/new: 取模型列表失败(会话照常可用): %v", err)
		} else if len(m.AvailableModels) > 0 {
			res.Models = &m
		}
		return res, nil

	case "session/set_model":
		var p SetModelParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/set_model 参数解析失败: " + err.Error()}
		}
		if strings.TrimSpace(p.SessionID) == "" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/set_model 缺少 sessionId"}
		}
		if strings.TrimSpace(p.ModelID) == "" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/set_model 缺少 modelId"}
		}
		m, err := s.agent.SetModel(ctx, p.SessionID, p.ModelID)
		if err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
		return SetModelResult{Models: m}, nil

	case "session/prompt":
		var p struct {
			SessionID string         `json:"sessionId"`
			Prompt    []contentBlock `json:"prompt"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/prompt 参数解析失败: " + err.Error()}
		}
		if strings.TrimSpace(p.SessionID) == "" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/prompt 缺少 sessionId"}
		}
		text, files := parsePromptBlocks(p.Prompt)
		reason, err := s.agent.Prompt(ctx, PromptRequest{SessionID: p.SessionID, Text: text, Files: files}, s)
		if err != nil {
			if err == ErrCancelled || ctx.Err() != nil {
				return PromptResult{StopReason: StopCancelled}, nil
			}
			return nil, &RPCError{Code: CodeInternalError, Message: err.Error()}
		}
		return PromptResult{StopReason: reason}, nil

	case "session/cancel":
		var p CancelParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/cancel 参数解析失败: " + err.Error()}
		}
		s.agent.Cancel(p.SessionID)
		return nil, nil
	}
	return nil, &RPCError{Code: CodeMethodNotFound, Message: "未实现方法 " + method}
}

// handleNotify 处理客户端通知(目前只有 session/cancel;协议也允许它作为请求发来,
// 那种情况走 handle)。
func (s *Server) handleNotify(method string, params json.RawMessage) {
	if method != "session/cancel" {
		return
	}
	var p CancelParams
	if err := json.Unmarshal(params, &p); err != nil {
		return
	}
	s.agent.Cancel(p.SessionID)
}

/* ---------------- Server 实现 Client ---------------- */

// Update 推送 session/update 通知。
func (s *Server) Update(sessionID string, update any) error {
	return s.conn.notifyPeer("session/update", map[string]any{
		"sessionId": sessionID,
		"update":    update,
	})
}

// RequestPermission 请求用户对一次工具调用表态。
func (s *Server) RequestPermission(ctx context.Context, params RequestPermissionParams) (string, error) {
	raw, err := s.conn.call(ctx, "session/request_permission", params)
	if err != nil {
		return "", err
	}
	var res requestPermissionResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	if res.Outcome.Outcome != "selected" {
		return "", ErrCancelled
	}
	return res.Outcome.OptionID, nil
}

/* ---------------- prompt 内容块归一 ---------------- */

// parsePromptBlocks 把客户端的 prompt 内容块拆成「文本 + 本地文件路径」。
// 我们只声明支持 text 与 resource_link;其余类型(image / audio / 内联 resource)
// 按协议客户端本不该发,收到就忽略,不猜语义。
func parsePromptBlocks(blocks []contentBlock) (text string, files []string) {
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				parts = append(parts, b.Text)
			}
		case "resource_link":
			if p := fileURIToPath(b.URI); p != "" {
				files = append(files, p)
			}
		}
	}
	return strings.Join(parts, "\n\n"), files
}

// fileURIToPath 把 resource_link 的 uri 还原成本地绝对路径。
// 客户端给 file:///C:/x/a.go 形式的 URI;个别实现直接给裸路径,一并兼容。
func fileURIToPath(uri string) string {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(uri), "file:") {
		return uri
	}
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	p := u.Path
	if p == "" {
		p = u.Opaque
	}
	// Windows:file:///C:/dir → /C:/dir,去掉 URI 形式特有的一级斜杠
	if len(p) > 2 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return p
}
