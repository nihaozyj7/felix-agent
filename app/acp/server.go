package acp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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

// PromptRequest 归一后的用户输入:文本 + 附件路径 + 内联图片 + 内嵌文本资源。
// 协议层已经把内容块拆好(含 base64 解码与上限校验),agent 侧不用再关心 ACP 的消息结构。
type PromptRequest struct {
	SessionID string
	Text      string
	Files     []string         // resource_link 指向的本地文件路径
	Images    []PromptImage    // image 块(已解码);宿主负责落盘成附件
	Resources []PromptResource // resource 块的文本内容;宿主负责落盘成附件文件
}

// prompt 内容块的限制(客户端可控的任意大 JSON,在协议层就要拦住):
//   - 图片张数与 Felix 单条消息的图片附件上限同口径(见 agent.MaxAttachedImages)
//   - 单张图片字节上限与 Felix 图片附件上限同口径(20MB)
//   - 内嵌文本资源按个/按总量限制,避免把整棵代码树塞进一条 prompt
const (
	MaxPromptImages        = 4
	MaxPromptImageBytes    = 20 << 20
	MaxPromptResources     = 8
	MaxPromptResourceBytes = 1 << 20
	MaxPromptResourceTotal = 2 << 20
)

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
				// 接受内联图片(image)与内嵌文本资源(resource.text);音频不支持
				PromptCapabilities: PromptCapabilities{Image: true, EmbeddedContext: true},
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
		// 客户端可随 session/new 带初始 configOptions(如模型):先校验形状,建完会话再应用
		initOpts, rpcErr := parseSessionConfigOptions(p.ConfigOptions)
		if rpcErr != nil {
			return nil, rpcErr
		}
		id, err := s.agent.NewSession(ctx, p)
		if err != nil {
			return nil, &RPCError{Code: CodeInternalError, Message: err.Error()}
		}
		s.applySessionConfigOptions(ctx, id, initOpts)
		res := NewSessionResult{SessionID: id}
		// 模型集合只是「让客户端画个下拉」,取不到不该让建会话失败:
		// 记日志并省略 models / configOptions,客户端按「本 agent 不提供模型选择」处理。
		if m, err := s.agent.Models(ctx, id); err != nil {
			log.Printf("ACP session/new: 取模型列表失败(会话照常可用): %v", err)
		} else if len(m.AvailableModels) > 0 {
			res.Models = &m
			// ACP v1 的 configOptions:与旧 models 字段同源同步,新客户端优先用它
			res.ConfigOptions = modelConfigOptions(m)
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
		m, rpcErr := s.setSessionModel(ctx, p.SessionID, p.ModelID)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return SetModelResult{Models: m, ConfigOptions: modelConfigOptions(m)}, nil

	case "session/set_config_option":
		// ACP v1 的配置项入口:模型与思考等级
		return s.setConfigOption(ctx, params)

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
		in, err := parsePromptInput(p.Prompt)
		if err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/prompt 内容块无效: " + err.Error()}
		}
		reason, err := s.agent.Prompt(ctx, PromptRequest{
			SessionID: p.SessionID,
			Text:      in.Text,
			Files:     in.Files,
			Images:    in.Images,
			Resources: in.Resources,
		}, s)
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

// promptInput prompt 内容块归一后的结果。
type promptInput struct {
	Text      string
	Files     []string
	Images    []PromptImage
	Resources []PromptResource
}

// parsePromptInput 把客户端的 prompt 内容块拆成文本、文件路径、内联图片与内嵌文本资源。
// 声明支持 text / resource_link / image / resource(仅文本);audio 等其余类型忽略。
// 声明支持的类型块如果超限或格式不对直接报错:不静默丢掉用户发来的图片/文本。
func parsePromptInput(blocks []contentBlock) (promptInput, error) {
	var in promptInput
	parts := make([]string, 0, len(blocks))
	resourceTotal := 0
	for i, b := range blocks {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				parts = append(parts, b.Text)
			}
		case "resource_link":
			if p := fileURIToPath(b.URI); p != "" {
				in.Files = append(in.Files, p)
			}
		case "image":
			img, err := decodePromptImage(b)
			if err != nil {
				return promptInput{}, fmt.Errorf("第 %d 个内容块: %w", i+1, err)
			}
			if len(in.Images) >= MaxPromptImages {
				return promptInput{}, fmt.Errorf("图片最多 %d 张", MaxPromptImages)
			}
			in.Images = append(in.Images, img)
		case "resource":
			res, ok, err := parsePromptResource(b)
			if err != nil {
				return promptInput{}, fmt.Errorf("第 %d 个内容块: %w", i+1, err)
			}
			if !ok {
				continue
			}
			if len(in.Resources) >= MaxPromptResources {
				return promptInput{}, fmt.Errorf("内嵌文本资源最多 %d 个", MaxPromptResources)
			}
			resourceTotal += len(res.Text)
			if resourceTotal > MaxPromptResourceTotal {
				return promptInput{}, fmt.Errorf("内嵌文本资源总量超过 %dKB 上限", MaxPromptResourceTotal>>10)
			}
			in.Resources = append(in.Resources, res)
		}
	}
	in.Text = strings.Join(parts, "\n\n")
	return in, nil
}

// decodePromptImage 解码一个 image 块:校验 mimeType、base64 解码大小与字节上限。
// 先按 base64 长度预判再解码,避免一个几十 MB 的非法字符串先 Decode 再拒。
func decodePromptImage(b contentBlock) (PromptImage, error) {
	mime := strings.ToLower(strings.TrimSpace(b.MimeType))
	if !strings.HasPrefix(mime, "image/") {
		return PromptImage{}, fmt.Errorf("不支持的图片类型 %q", b.MimeType)
	}
	data := strings.TrimSpace(b.Data)
	if data == "" {
		return PromptImage{}, errors.New("图片缺少 base64 data")
	}
	if len(data) > base64.StdEncoding.EncodedLen(MaxPromptImageBytes)+4 {
		return PromptImage{}, fmt.Errorf("图片超过 %dMB 上限", MaxPromptImageBytes>>20)
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return PromptImage{}, errors.New("图片 base64 解码失败")
	}
	if len(raw) == 0 {
		return PromptImage{}, errors.New("图片内容为空")
	}
	if len(raw) > MaxPromptImageBytes {
		return PromptImage{}, fmt.Errorf("图片超过 %dMB 上限", MaxPromptImageBytes>>20)
	}
	return PromptImage{MimeType: mime, Data: raw}, nil
}

// parsePromptResource 解析一个 resource 块。只接受内嵌文本(text);
// 空资源(无 text 无 blob)返回 ok=false 忽略,二进制 blob 报错。
func parsePromptResource(b contentBlock) (PromptResource, bool, error) {
	if b.Resource == nil {
		return PromptResource{}, false, errors.New("resource 块缺少 resource 字段")
	}
	r := b.Resource
	if strings.TrimSpace(r.Text) == "" {
		if strings.TrimSpace(r.Blob) != "" {
			return PromptResource{}, false, errors.New("内嵌资源只支持文本,不支持二进制 blob")
		}
		return PromptResource{}, false, nil
	}
	if len(r.Text) > MaxPromptResourceBytes {
		return PromptResource{}, false, fmt.Errorf("内嵌文本资源超过 %dKB 上限", MaxPromptResourceBytes>>10)
	}
	return PromptResource{URI: r.URI, MimeType: r.MimeType, Text: r.Text}, true, nil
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
