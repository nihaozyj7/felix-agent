package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"felix/agent"
)

// 编译期断言:*App 实现 agent.Host(依赖倒置边界,后续引擎经此调用宿主能力)。
var _ agent.Host = (*App)(nil)

/* ================= Host 适配层 =================
 * 把 agent 引擎所需的宿主能力接口映射到 App 现有实现。引擎逻辑迁移完成后,
 * runAgent 将改经 agent.Engine 调用这些方法;当前仅就位,不改变运行路径。
 */

// Emit 推送流式事件。
func (a *App) Emit(ev agent.StreamEvent) { a.emitStream(ev) }

// AskTool 请求用户确认一次工具调用。
func (a *App) AskTool(ctx context.Context, ev agent.StreamEvent, toolName, args string) bool {
	return a.requestToolAsk(ctx, ev, toolName, args)
}

// AskLoop 疑似循环时询问用户是否继续。
func (a *App) AskLoop(ctx context.Context, req agent.StreamRequest, detail string) bool {
	return a.requestLoopAsk(ctx, req, detail)
}

// AskForm 请求用户填写表单(ask_user)。
func (a *App) AskForm(ctx context.Context, convId, requestId, callId, formJSON string) (string, error) {
	return a.requestForm(ctx, convId, requestId, callId, formJSON)
}

// ToolSchemas 组装提供给模型的工具 schema(内置 + MCP,过滤禁用项)。
// model 决定工具看到的「自身能力说明」(view_image 在支持读图的模型下只要 path)。
func (a *App) ToolSchemas(disabled map[string]bool, model string) []map[string]any {
	cfg := a.loadSettings()
	view := agent.ToolView{
		Model:         model,
		VisionCapable: slices.Contains(cfg.VisionModels, model),
		HelperModel:   cfg.VisionHelperModel,
		VideoCapable:  slices.Contains(cfg.VideoModels, model),
		VideoHelper:   cfg.VideoHelperModel,
	}
	tools := make([]map[string]any, 0)
	for _, t := range builtinToolSchemasFor(view) {
		if name, _ := t["function"].(map[string]any)["name"].(string); disabled[name] {
			continue
		}
		tools = append(tools, t)
	}
	for _, t := range a.mcpToolSchemas() {
		if name, _ := t["function"].(map[string]any)["name"].(string); disabled[name] {
			continue
		}
		tools = append(tools, t)
	}
	return compactToolSchemas(tools)
}

// FindTool 按名查找工具(内置或 MCP)。
func (a *App) FindTool(name string) (*agent.Tool, bool) {
	if t := findBuiltinTool(name); t != nil {
		return t, true
	}
	if isMCPTool(name) {
		return &agent.Tool{Name: name, ReadOnly: a.mcpToolReadOnly(name)}, true
	}
	return nil, false
}

// ExecuteTool 执行一个工具(内置或 MCP)。
func (a *App) ExecuteTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	return a.executeTool(ctx, name, args)
}

// Compact 上下文压缩(价值分级 + 摘要)。
func (a *App) Compact(ctx context.Context, convId, baseURL, apiKey string, messages *[]map[string]any, ctxLimit int) (int, int, string) {
	return a.compactMessages(ctx, convId, baseURL, apiKey, a.loadSettings(), messages, ctxLimit)
}

// FeedResult 决定工具结果回填给模型的文本。
func (a *App) FeedResult(convId, toolName string, args json.RawMessage, result string, err error) (string, string) {
	return a.feedResult(convId, toolName, args, result, err)
}

// SystemContext 返回注入 system prompt 的记忆与 skill 索引文本。
func (a *App) SystemContext(ws string) string {
	cfg := a.loadSettings()
	var sb strings.Builder
	if g := globalMemoryText(); strings.TrimSpace(g) != "" {
		sb.WriteString("## 全局记忆\n")
		sb.WriteString(strings.TrimSpace(g))
		sb.WriteString("\n\n")
	}
	if mem := workspaceMemory(ws); mem != "" {
		sb.WriteString(mem)
		sb.WriteString("\n\n")
	}
	// 工具使用约定:工具「怎么用」属于 system prompt 的职责,
	// 工具描述只说明自己是什么(片段 prompts/tool_guide.md,用户可覆盖)。
	if guide := strings.TrimSpace(promptText("tool_guide", nil)); guide != "" {
		sb.WriteString(guide)
		sb.WriteString("\n\n")
	}
	if idx := skillIndexText(cfg, ws); idx != "" {
		sb.WriteString(idx)
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}

// HTTPClient 返回用于 LLM 流式调用的 HTTP 客户端。
func (a *App) HTTPClient() *http.Client { return a.llmHTTPClient() }

// ContextOverrides 返回当前设置的「按模型输入上下文 / 输出上限 / 压缩阈值」覆盖值。
// 每次调用重读最新设置,供引擎每轮刷新压缩判定口径:用户在长工具循环进行中
// 调整后立即生效。返回值 <= 0 表示未单独设置,引擎沿用请求解析值。
func (a *App) ContextOverrides(model string) (int, int, float64) {
	s := a.loadSettings()
	var input, output int
	if mc, ok := s.ModelContexts[model]; ok {
		if mc.Input >= 1024 {
			input = mc.Input
		}
		if mc.Output > 0 {
			output = mc.Output
		}
	}
	th := s.CompressThreshold
	if th <= 0 || th > 100 {
		th = 0
	}
	return input, output, th
}

// SamplingParams 返回某模型本轮实际使用的采样参数(温度 / top_p)。
// 模型在「模型列表 → 编辑模型 → 生成参数」里单独配了就优先用它,
// 未配置项(ParamInherit)回退全局设置。引擎每轮请求前调用一次
// (见 agent.Sampler),因此用户在设置里调整后,正在跑的工具循环下一轮即生效。
func (a *App) SamplingParams(model string) (float64, float64) {
	s := a.loadSettings()
	t, p := s.Temperature, s.TopP
	if mp, ok := s.ModelParams[model]; ok {
		if mp.Temperature >= 0 {
			t = mp.Temperature
		}
		if mp.TopP > 0 {
			p = mp.TopP
		}
	}
	return t, p
}

// agentConfig 从完整设置提取引擎所需的精简配置。
func (s Settings) agentConfig() agent.Config {
	return agent.Config{
		Language:          s.Language,
		Temperature:       s.Temperature,
		TopP:              s.TopP,
		CompressThreshold: s.CompressThreshold,
		PermissionMode:    s.PermissionMode,
		ToolPermissions:   s.ToolPermissions,
		DisabledTools:     s.DisabledTools,
		AutoContinue:      s.AutoContinue,
		VisionModels:      s.VisionModels,
		VideoModels:       s.VideoModels,
		PromptFunc:        agentPromptFunc,
	}
}

// buildAgentSystem 构建 agent 模式 system prompt(宿主侧入口:从完整设置 + 工作区)。
// 引擎侧已迁移至 agent.BuildAgentSystem;此处保留宿主便利包装,供集成测试与旧调用使用。
func buildAgentSystem(cfg Settings, ws string) string {
	return agent.BuildAgentSystem(cfg.agentConfig(), ws, &App{})
}

// ToolAskConfirmed 返回指定工具调用 id 是否已被用户确认。
func (a *App) ToolAskConfirmed(callId string) bool { return a.toolAskConfirmed(callId) }

// OutsideWriteTarget 判断写工具调用是否指向当前对话工作区之外的路径。
func (a *App) OutsideWriteTarget(tool string, args json.RawMessage, ws string) string {
	return outsideWriteTarget(tool, args, ws)
}

// CommandYoloSkip 判断 run_command 在 yolo 模式下是否可直接放行(命令级风险)。
func (a *App) CommandYoloSkip(cfg agent.Config, tool *agent.Tool, args json.RawMessage, ws string) bool {
	if tool.Name != "run_command" || cfg.PermissionMode != "yolo" {
		return false
	}
	return classifyCommandArgs(args, ws) == CommandRiskLow
}

// ToolLabel 返回工具的可读显示名:内置工具取中文名,MCP 工具为「服务 / 工具」;未知工具返回空。
func (a *App) ToolLabel(name string) string { return toolDisplayLabel(name) }

// runAgent 执行一轮 agent 对话(委托 agent.Engine.Run;保留宿主侧入口,便于测试与兼容)。
// 测试手工构造 App 时 engine 可能未初始化,此处懒创建。
func (a *App) runAgent(req StreamRequest, cfg Settings, baseURL, apiKey, model string) {
	if a.engine == nil {
		a.engine = agent.NewEngine(a)
		a.engine.SetBaseContext(a.ctx)
	}
	// 图片预处理:一律只把本地路径拼进消息,由模型自行决定是否调 view_image
	a.prepareImages(&req)
	// 视频预处理:与图片同构,只发路径,由模型自行决定是否调 view_video
	a.prepareVideos(&req)
	// 文件/文件夹预处理:只去重与判空,不读内容
	a.prepareFiles(&req)
	// 四类附件的路径清单统一前置到 prompt 最前面(图片/视频的说明也从「后置」改为「前置」)
	attachAttachmentPrefix(&req)
	ws, _ := workspaceFor(req.ConvId)
	a.engine.Run(req, cfg.agentConfig(), ws, baseURL, apiKey, model)
}

// RegisterBgTask 注册后台任务(工具 handler 经此登记 run_command background 任务)。
func (a *App) RegisterBgTask(task agent.BgTask) {
	if t, ok := task.(*bgTask); ok {
		a.registerBgTask(t)
	}
}

// GetBgTask 按 id 取后台任务(按对话隔离校验)。
func (a *App) GetBgTask(ctx context.Context, id string) (agent.BgTask, error) {
	return a.getBgTask(ctx, id)
}

// LoadSkill 加载指定技能的完整指引正文;未找到返回错误。
func (a *App) LoadSkill(ctx context.Context, name, ws string) (string, error) {
	cfg := a.loadSettings()
	for _, s := range scanSkills(cfg, ws) {
		if s.Name == name {
			body := loadSkillBody(s.Path)
			if body == "" {
				return "", fmt.Errorf("技能 %s 正文为空", name)
			}
			return body, nil
		}
	}
	return "", fmt.Errorf("未找到技能 %q,可用的技能见 system prompt 索引", name)
}
