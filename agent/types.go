// Package agent 提供大模型对话的 agent 引擎(工具调用循环)。
//
// 本包只承载与宿主无关的引擎逻辑与共享类型,通过 Host 接口注入外部能力
// (事件发射、工具执行、上下文压缩、用户确认、记忆注入、后台任务宿主等),
// 便于脱离具体应用(如 Felix)独立复用与测试。内置工具、MCP、工作区、记忆、
// skill 等具体实现留在宿主(main 包),经接口与注册机制接入。
package agent

import (
	"context"
	"encoding/json"
)

/* ---------------- 对话与流式事件类型 ---------------- */

// ChatMsg 一条对话消息(role + 纯文本内容)。
//
// 除 user/assistant 纯文本外,还支持「工具往返」消息,用于恢复被中断的对话
// (前端把气泡里已完成的工具轮次原样回传,引擎据此续跑最后一轮请求):
//   - assistant 消息可带 ToolCalls(该轮模型发起的工具调用,可同时带正文 Content);
//   - tool 消息用 ToolCallID 指向所属调用,Content 为工具结果文本。
// 正常请求(history 只有 user/assistant 纯文本)行为不变。
type ChatMsg struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"toolCalls,omitempty"`
	ToolCallID string     `json:"toolCallId,omitempty"`
}

// StreamRequest 一次流式对话请求(前端发起;含模型与上下文预算、摘要复用信息)。
type StreamRequest struct {
	Prompt    string    `json:"prompt"`
	History   []ChatMsg `json:"history"`
	Model     string    `json:"model"`
	ConvId    string    `json:"convId"`
	RequestId string    `json:"requestId"`
	Thinking  string    `json:"thinking"` // 思考强度档位 off/low/medium/high(注入 thinking 参数;纯推理模型自动忽略)
	// 模型上下文窗口上限(前端按模型表解析 auto 后传入;0 = 宿主兜底默认)
	// 用于上下文预算检查与摘要压缩触发
	MaxContextTokens int `json:"maxContextTokens"`
	// 模型输出上限(tokens;前端按「模型列表 → 输出上限」传入,0 = 不注入 max_tokens,
	// 由模型自行决定输出长度)
	MaxOutputTokens int `json:"maxOutputTokens"`
	// 早期对话已被压缩为摘要的部分(前端 compacted 回传):
	// CompactedSummary 为摘要文本,CompactedCount 为其覆盖的前端历史条数。
	// 引擎直接用摘要替换该段历史,避免每轮重复压缩同样的旧内容(A1)。
	CompactedSummary string `json:"compactedSummary"`
	CompactedCount   int    `json:"compactedCount"`
	// 本次请求附加的图片(本地路径)。宿主在调用 Engine.Run 前据此预处理:
	//   - 模型支持图片 → 读取转 data URI 填入 VisionImages,最后一条 user 消息用 vision content
	//   - 模型不支持 → 复制到临时目录,Prompt 中已拼接本地路径链接文本
	Images []ImageInput `json:"images,omitempty"`
	// 本次请求附加的视频引用(本地绝对路径;宿主据此抽帧/转码后填入 VisionVideos)
	Videos []VideoInput `json:"videos,omitempty"`
	// 本次请求附加的文件与文件夹(本地绝对路径;只把路径与是否为目录写进 Prompt,
	// 不预读内容,由模型自行决定用 ls / read 等工具查看)
	Files []FileInput `json:"files,omitempty"`
	// 已预处理好的图片 data URI(宿主填充;非空时最后一条 user 消息 content 用 vision 数组)
	VisionImages []VisionImage `json:"visionImages,omitempty"`
	// 已预处理好的视频 data URI(宿主填充;非空时随图片一起进同一条 user 消息)
	VisionVideos []VisionVideo `json:"visionVideos,omitempty"`
}

// ImageInput 一次请求附加图片的引用(本地绝对路径)。
type ImageInput struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// VideoInput 一次请求附加视频的引用(本地绝对路径)。
type VideoInput struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// FileInput 一次请求附加的文件或文件夹引用(本地绝对路径)。
// IsDir 只用于让模型知道该用 ls 还是 read,宿主不预读任何内容。
type FileInput struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
}

// VisionImage 已转成 data URI 的图片(OpenAI vision content 用)。
type VisionImage struct {
	DataURI string `json:"dataUri"` // data:image/png;base64,...
	Name    string `json:"name"`
}

// VisionVideo 已转成 data URI 的视频(OpenAI 兼容扩展的 video_url part)。
// 服务端按 FPS 自行抽帧理解,因此这里只带「帧率 + 精度档位 + 时长」这三样元信息,
// 不携带帧图片本身(帧只在本机合成视频时用)。
type VisionVideo struct {
	DataURI     string  `json:"dataUri"`               // data:video/mp4;base64,...
	Name        string  `json:"name"`                  // 展示名(工作区相对路径或文件名)
	FPS         float64 `json:"fps,omitempty"`         // 每秒抽帧数(0 = 用服务端默认)
	Resolution  string  `json:"resolution,omitempty"`  // 单帧精度档位:""(default) | "max"
	DurationSec float64 `json:"durationSec,omitempty"` // 时长(秒),仅用于 token 估算
}

// Usage 一次模型调用的用量统计。
type Usage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	CacheHitTokens   int `json:"cacheHitTokens"`
	CacheMissTokens  int `json:"cacheMissTokens"`
	// 思考过程 token(部分 API 提供 reasoning_tokens 或
	// completion_tokens_details.reasoning_tokens;拿不到时为 0)
	ReasoningTokens int `json:"reasoningTokens"`
}

// StreamEvent 流式对话过程中推送给前端的事件。
type StreamEvent struct {
	Kind string `json:"kind"` // "start" | "think_begin" | "think_delta" | "think_end" | "text_begin" | "text_delta" | "text_end" | "tool_begin" | "tool_result" | "tool_ask" | "tool_form" | "usage" | "loop_detected" | "context_compacted" | "model_retry" | "model_switched" | "auto_continue" | "done" | "error"
	Seq  uint64 `json:"seq"`  // 事件全局序号(发射方统一分配,单调递增)
	// 段事件字段:think/text 段用 SegId 标识,增量统一走 Delta(think_delta / text_delta)
	SegId        string `json:"segId,omitempty"`
	ConvId       string `json:"convId"`
	RequestId    string `json:"requestId"`
	Model        string `json:"model"`
	Delta        string `json:"delta,omitempty"`        // 段增量(think_delta / text_delta)
	Content      string `json:"content,omitempty"`      // done:全部轮次正文拼接(段间 --- 分隔)
	ThinkContent string `json:"thinkContent,omitempty"` // done:全部轮次思考拼接
	Error        string `json:"error,omitempty"`
	Usage        *Usage `json:"usage,omitempty"`
	FirstMs      int64  `json:"firstMs,omitempty"`
	TotalMs      int64  `json:"totalMs,omitempty"`
	/* ---- agent 工具调用事件字段 ---- */
	CallId      string       `json:"callId,omitempty"`      // 工具调用 id
	Tool        string       `json:"tool,omitempty"`        // 工具名
	ToolLabel   string       `json:"toolLabel,omitempty"`   // MCP 工具可读原名(server / tool),供前端显示
	Args        string       `json:"args,omitempty"`        // 工具参数(JSON 字符串)
	Result      string       `json:"result,omitempty"`      // 工具执行结果
	Round       int          `json:"round,omitempty"`       // 工具循环轮次
	Attachments []Attachment `json:"attachments,omitempty"` // 工具结果附件(如 show_files / 变更文件展示)
	/* ---- context_compacted 事件字段(A1:摘要复用) ---- */
	Summary      string `json:"summary,omitempty"`      // 生成的摘要(空 = 未生成,如免费裁剪或降级丢弃)
	CoveredCount int    `json:"coveredCount,omitempty"` // 被覆盖的前端历史条数(user + 纯文本 assistant)
	/* ---- ctx_budget 事件字段:本轮真实预算口径(前端阈值刻度与后端一致) ---- */
	CtxLimit    int     `json:"ctxLimit,omitempty"`    // 模型上下文窗口
	CtxFixed    int     `json:"ctxFixed,omitempty"`    // system + 工具 schema 固定开销
	CtxBudget   int     `json:"ctxBudget,omitempty"`   // 消息预算(窗口 - 固定开销 - 输出预留 - 余量)
	CtxTrigger  int     `json:"ctxTrigger,omitempty"`  // 触发压缩的窗口占用 token(窗口 × 阈值%,含固定开销)
	CtxEst      int     `json:"ctxEst,omitempty"`      // 本轮消息估算 token
	CtxPressure float64 `json:"ctxPressure,omitempty"` // 上下文压力 0~1(工具结果预览按此缩放)
}

// Attachment 附件(show_files 展示的文件;前端据此渲染文件卡片)。
type Attachment struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Group string `json:"group,omitempty"`
	Intro string `json:"intro,omitempty"`
	// External 文件在本轮对话工作区之外(如用户自己的现有文件):
	// 前端据此把「另存为」换成「打开所在位置」——它本来就在用户磁盘上。
	External bool `json:"external,omitempty"`
}

/* ---------------- 工具类型 ---------------- */

// ToolHandler 工具执行函数。ctx 中携带工作区、对话、调用上下文等信息
// (见 ToolContext)。
type ToolHandler func(ctx context.Context, args json.RawMessage) (string, error)

// Tool 一个工具的完整定义。
type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"readOnly"`  // 只读工具默认放行
	AlwaysAsk   bool   `json:"alwaysAsk"` // 危险工具(如 desktop):除 yolo 外必须用户确认
	// NoConfirm 永不询问用户(任何权限模式下都直接放行):工具自己已内置风控,
	// 或风险由宿主在工具内部硬拦。命令执行工具用它——命令权限只保留宿主侧的
	// 极危黑名单硬拦截,不再逐次弹确认条。
	NoConfirm bool `json:"noConfirm"`
	// NoTimeout 工具自带超时(如命令执行工具最长 30 分钟),引擎不再额外套
	// agentToolTime 的 300s 硬超时。
	NoTimeout bool `json:"noTimeout"`
	// ReadOnlyByArgs 按调用参数判定只读的可选钩子(为 nil 时回落到 ReadOnly)。
	// 用于「一个工具里既有只读操作又有写操作」的场景(如 background:
	// action=read/wait 只读、action=kill 要确认)。
	ReadOnlyByArgs func(args json.RawMessage) bool `json:"-"`
	Schema         json.RawMessage                 `json:"schema"` // OpenAI function parameters JSON Schema
	Handler        ToolHandler                     `json:"-"`
	// Dynamic 按当前模型能力定制描述与参数 schema(可选;为 nil 时用 Description/Schema)。
	// 引擎不解释其内容,只把当前视图交给宿主渲染:同一个工具在不同能力模型下
	// 可以是「附图给我」也可以是「传 prompt 让读图模型代看」。
	Dynamic func(ToolView) (description string, schema json.RawMessage) `json:"-"`
}

// IsReadOnly 判断该次调用是否只读:有 ReadOnlyByArgs 钩子时按参数判定,否则取 ReadOnly。
func (t *Tool) IsReadOnly(args json.RawMessage) bool {
	if t.ReadOnlyByArgs != nil {
		return t.ReadOnlyByArgs(args)
	}
	return t.ReadOnly
}

// ToolView 渲染动态工具说明时的当前对话视图。
type ToolView struct {
	Model         string // 本轮使用的模型名
	VisionCapable bool   // 该模型是否支持图片输入
	HelperModel   string // 设置中的读图模型(空 = 未配置)
	VideoCapable  bool   // 该模型是否支持视频输入
	VideoHelper   string // 设置中的视频代看模型(空 = 未配置)
}
