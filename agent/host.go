package agent

import (
	"context"
	"encoding/json"
	"net/http"
)

// BgTask 后台任务(run_command background:true 启动的进程)的抽象视图。
// 宿主提供具体实现,工具 handler 经此读取输出/状态/退出信息。
type BgTask interface {
	Command() string
	StatusText() string
	ReadOutput(offset int) (text string, newOffset int)
	ExitInfo() (exited bool, exitCode int)
	Pid() int
	Done() <-chan struct{}
}

// Host 是 agent 引擎依赖的宿主契约。宿主(应用)实现该接口,提供事件发射、
// 工具执行、上下文压缩、用户确认、记忆注入等外部能力,使引擎逻辑与具体
// 应用解耦、可独立复用与测试。
//
// 内置工具、MCP、工作区、记忆、skill 等具体实现全部由宿主负责,引擎只
// 通过本接口调用它们,不感知实现细节。
type Host interface {
	// Emit 推送一个流式事件。
	Emit(ev StreamEvent)

	// AskTool 请求用户确认一次工具调用;返回是否允许。
	AskTool(ctx context.Context, ev StreamEvent, toolName, args string) bool
	// AskLoop 检测到疑似循环时询问用户是否继续;返回是否继续。
	AskLoop(ctx context.Context, req StreamRequest, detail string) bool
	// AskForm 请求用户填写表单(ask_user);返回可读化回答文本。
	AskForm(ctx context.Context, convId, requestId, callId, formJSON string) (string, error)

	// ToolSchemas 组装提供给模型的工具 schema(内置 + MCP,过滤禁用项)。
	// model 为本轮使用的模型名:工具可据此渲染与自身能力相关的说明(view_image 等)。
	ToolSchemas(disabled map[string]bool, model string) []map[string]any
	// FindTool 按名查找工具(内置或 MCP);未找到返回 false。
	FindTool(name string) (*Tool, bool)
	// ExecuteTool 执行一个工具(内置或 MCP)。
	ExecuteTool(ctx context.Context, name string, args json.RawMessage) (string, error)

	// Compact 上下文压缩(价值分级 + 摘要);返回被移除条数与覆盖的前端历史条数。
	Compact(ctx context.Context, convId, baseURL, apiKey string, messages *[]map[string]any, ctxLimit int) (removed, coveredFront int, summary string)
	// FeedResult 决定工具结果回填给模型的文本(价值分级 + 落盘 + 预览)。
	FeedResult(convId, toolName string, args json.RawMessage, result string, err error) (string, string)

	// SystemContext 返回注入 system prompt 的记忆与 skill 索引文本。
	SystemContext(ws string) string

	// HTTPClient 返回用于 LLM 流式调用的 HTTP 客户端(连接池复用)。
	HTTPClient() *http.Client

	// ToolAskConfirmed 返回指定工具调用 id 是否已被用户确认(单工具 ask 覆盖时复查)。
	ToolAskConfirmed(callId string) bool
	// OutsideWriteTarget 判断一次写工具调用是否指向当前对话工作区之外的路径。
	// 返回越界目标的绝对路径(空串表示不涉及或以工作区为目标)。
	OutsideWriteTarget(tool string, args json.RawMessage, ws string) string
	// CommandYoloSkip 判断 run_command 在 yolo 模式下是否可直接放行(命令级风险)。
	CommandYoloSkip(cfg Config, tool *Tool, args json.RawMessage, ws string) bool
	// ToolLabel 返回工具的可读显示名(MCP 工具返回 server / tool;否则返回空)。
	ToolLabel(name string) string

	// RegisterBgTask 注册后台任务(工具 handler 经此登记 run_command background 任务)。
	RegisterBgTask(task BgTask)
	// GetBgTask 按 id 取后台任务(按对话隔离校验由宿主实现)。
	GetBgTask(ctx context.Context, id string) (BgTask, error)
	// LoadSkill 加载指定技能的完整指引正文;未找到返回错误。
	LoadSkill(ctx context.Context, name, ws string) (string, error)
	// VisionDescribe 用设置中的「读图模型」描述一张图片:当前模型不支持图片输入时,
	// view_image 经此代看,再把文字结论回填给当前模型。
	VisionDescribe(ctx context.Context, dataURI, prompt string) (string, error)
	// VideoDescribe 用设置中的「视频代看模型」描述一段视频:当前模型不支持视频输入时,
	// view_video 经此代看,再把文字结论回填给当前模型。
	VideoDescribe(ctx context.Context, dataURI string, fps float64, prompt string) (string, error)
	// VideoPrefs 返回视频处理相关设置:ffmpeg 路径(空 = 自动探测)与默认抽帧帧率。
	VideoPrefs() (ffmpegPath string, fps float64)

	// ContextOverrides 返回用户当前设置的上下文相关覆盖值(引擎每轮重读,运行中
	// 调整「输入上下文 / 输出上限 / 压缩阈值」立即生效,不再沿用请求开始时的快照):
	// inputLimit / outputLimit 为该模型在「模型列表」里的输入上下文与输出上限,
	// thresholdPct 为压缩阈值百分比;任一返回值 <= 0 表示未单独设置,引擎沿用请求解析值。
	ContextOverrides(model string) (inputLimit, outputLimit int, thresholdPct float64)

	// CurrentModel 返回该对话当前选中的模型名:用户在一次工具调用循环进行中切换
	// 模型后,引擎在下一次模型请求前读取并改用新模型(空串 = 未切换,沿用请求模型)。
	CurrentModel(convId string) string
}

// Sampler 是宿主的可选能力:按模型解析「温度 / top_p」。引擎每轮模型请求前
// 重读(与 ContextOverrides 同构):模型级配置优先、未配置回退全局设置。
// 返回 <0 的项表示沿用引擎侧的配置快照。宿主不实现时引擎只用 Config 的全局值。
type Sampler interface {
	SamplingParams(model string) (temperature, topP float64)
}
