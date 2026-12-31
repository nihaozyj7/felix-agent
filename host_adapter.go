package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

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
// model 决定工具看到的「自身能力说明」(view_image 在支持读图的模型下只要 path);
// compact 为本请求的精简档位(引擎按窗口判定后显式传入),不再读包级开关。
func (a *App) ToolSchemas(disabled map[string]bool, model string, compact bool) []map[string]any {
	return a.toolSchemasFor(disabled, model, false, compact)
}

// builtinTool schemas 缓存:每轮 ToolSchemas 都会为全部内置工具渲染描述 + 反序列化
// Schema;同 view/提示词版本下结果不变,缓存后每轮只做过滤/克隆。
type builtinSchemaCacheKey struct {
	vision  bool
	helper  string
	shell   string
	version int64
}

var (
	builtinSchemaCacheMu sync.Mutex
	builtinSchemaCache   = map[builtinSchemaCacheKey][]map[string]any{}
)

func builtinSchemasCached(view agent.ToolView) []map[string]any {
	key := builtinSchemaCacheKey{
		vision:  view.VisionCapable,
		helper:  view.HelperModel,
		shell:   shellToolName(),
		version: promptCacheVersion(),
	}
	builtinSchemaCacheMu.Lock()
	if cached, ok := builtinSchemaCache[key]; ok {
		builtinSchemaCacheMu.Unlock()
		return cached
	}
	builtinSchemaCacheMu.Unlock()
	schemas := builtinToolSchemasFor(view)
	builtinSchemaCacheMu.Lock()
	if len(builtinSchemaCache) > 32 {
		builtinSchemaCache = map[builtinSchemaCacheKey][]map[string]any{}
	}
	builtinSchemaCache[key] = schemas
	builtinSchemaCacheMu.Unlock()
	return schemas
}

// toolSchemasFor 组装工具 schema。forCollab 表示调用方是协同 agent:
// 两侧能看到的协同工具不同(主对话不该看到 agent_ask/agent_report,
// 协同 agent 不该看到派单类),两张表见 collab_run.go。
// 用户设置「最大协同 agent 数」为 0(关闭协同)时,协同工具一律不注入 schema。
func (a *App) toolSchemasFor(disabled map[string]bool, model string, forCollab, compact bool) []map[string]any {
	cfg := a.loadSettings()
	view := agent.ToolView{
		Model:         model,
		VisionCapable: slices.Contains(cfg.VisionModels, model),
		HelperModel:   cfg.VisionHelperModel,
	}
	// OCR 工具默认关闭且要求引擎/模型已下载;未满足时对模型完全不可见。
	ocrReady := cfg.OCREnabled && ocrAvailable()
	// 协同关闭(CollabMaxAgents 0,归一化后不会为负):协同工具对模型完全不可见。
	collabOff := cfg.CollabMaxAgents <= 0
	tools := make([]map[string]any, 0)
	for _, t := range builtinSchemasCached(view) {
		name, _ := t["function"].(map[string]any)["name"].(string)
		if disabled[name] {
			continue
		}
		if name == "ocr" && !ocrReady {
			continue
		}
		if collabOff && collabToolNames[name] {
			continue
		}
		if forCollab && collabMainOnlyTools[name] {
			continue
		}
		if !forCollab && collabAgentOnlyTools[name] {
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
	return compactToolSchemas(tools, compact)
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
	if name == "ocr" {
		cfg := a.loadSettings()
		if !cfg.OCREnabled {
			return "", fmt.Errorf("OCR 工具未启用:请在「设置 → 工具」中启用并下载 OCR 推理引擎与模型")
		}
		if !ocrAvailable() {
			return "", fmt.Errorf("OCR 引擎与模型尚未下载:请在「设置 → 工具」中下载 OCR 推理引擎与模型")
		}
	}
	return a.executeTool(ctx, name, args)
}

// Compact 上下文压缩。
//
// 两条路径:
//   - 常规(阈值触发 / 用户点按钮):交给「带沙箱工作区的压缩子 agent」——把被压内容
//     落盘成段,子 agent 自己 ls/grep/read,产出结构化 JSON,再渲染成摘要;
//   - 溢出自救(上游已报超窗):继续走单次快速摘要。它对时间最敏感,等不了几分钟。
//
// 子 agent 路径失败时降级到单次摘要,绝不静默丢历史。
//
// 整个压缩过程在气泡里呈现为一张「压缩上下文」虚拟工具卡片:进度实时推,
// 终态由 defer 收口(任何返回路径都必须闭合它,否则卡片会永远转圈)。
func (a *App) Compact(ctx context.Context, convId, baseURL, apiKey string, messages *[]map[string]any, ctxLimit int) (removed, covered int, summary string) {
	card := a.startCompactCard(ctx, convId)
	started := time.Now()
	note := ""     // 终态文案(没压缩成功但也没失败时,告诉用户为什么)
	canceled := "" // 非空 = 用户取消,卡片显示「已取消」
	defer func() {
		switch {
		case canceled != "":
			card.finish("", canceled)
		case removed > 0:
			text := fmt.Sprintf("已压缩:清理 %d 条旧消息,摘要 %d 字(覆盖 %d 条历史)", removed, len([]rune(summary)), covered)
			if summary == "" {
				text = fmt.Sprintf("已压缩:清理 %d 条旧消息(摘要生成失败,旧消息已直接丢弃)", removed)
			}
			card.finish(text, "")
		default:
			card.finish(note, "")
		}
	}()

	if agent.CompactReason(ctx) != "overflow" {
		cfg := a.loadSettings()
		opt := compactRunOptions{
			ConvId:       convId,
			Messages:     messages,
			BaseURL:      baseURL,
			APIKey:       apiKey,
			CurrentModel: agent.Model(ctx),
			ThresholdPct: cfg.CompressThreshold,
			Quality:      compactQualityHigh,
			OnProgress:   card.progress,
		}
		s, segs, mode, err := a.runCompactAgent(ctx, opt)
		if err == nil {
			r, cov, applied := applyCompactSummary(ctx, messages, segs, s)
			appendCompactRecord(convId, CompactRecord{
				Mode: mode, BeforeTokens: applied.BeforeTokens, AfterTokens: applied.AfterTokens,
				DurationMs: time.Since(started).Milliseconds(), KeptUserMsgs: applied.KeptUserMsgs,
				Segments: applied.Segments, SummaryRunes: applied.SummaryRunes,
				Model:    firstNonEmpty(resolveCompactionModel(cfg, agent.Model(ctx)), cfg.DefaultModel),
				Inflated: applied.Inflated,
			})
			if r > 0 {
				return r, cov, s
			} else if applied.Inflated {
				// 压缩后没有变小,已回滚:按「无可压缩」继续走降级路径,并说明原因
				note = "压缩后占用没有下降(摘要过长或原文较短),历史保持不变"
			} else {
				// 摘要生成了却一条也没删掉:按「无可压缩」处理,继续走降级路径
				note = "压缩完成,但没有可移除的旧回合(历史保持不变)"
			}
		} else if compactCanceledBy(ctx, err) {
			// 用户停止:不降级(那时再去调模型反而更慢)
			canceled = "已取消压缩"
			return 0, 0, ""
		} else if errors.Is(err, context.DeadlineExceeded) {
			// 超时不是取消:降级到快速摘要,并在卡片上说明真实原因
			note = "压缩超时(上游响应太慢),已改用快速摘要"
		} else {
			// 子 agent 路径失败 → 降级到单次快速摘要,卡片上要写明原因
			note = "子 agent 路径未完成(" + err.Error() + "),已改用快速摘要"
		}
	}
	removed, covered, summary = a.compactMessages(ctx, convId, baseURL, apiKey, a.loadSettings(), messages, ctxLimit)
	if canceled == "" && note == "" && removed == 0 {
		note = "没有可压缩的旧内容(历史太短)"
	}
	return removed, covered, summary
}

// FeedResult 决定工具结果回填给模型的文本。
func (a *App) FeedResult(ctx context.Context, convId, toolName string, args json.RawMessage, result string, err error) (string, string) {
	return a.feedResult(ctx, convId, toolName, args, result, err)
}

// SystemContext 返回注入 system prompt 的记忆与 skill 索引文本。
// 工具使用约定不在其中:它属于常驻 base 片段(引擎渲染),工具描述只说明自己是什么。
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
	input := modelCtxInput(s, model)
	var output int
	if mc, ok := s.ModelContexts[model]; ok && mc.Output > 0 {
		output = mc.Output
	}
	th := s.CompressThreshold
	if th <= 0 || th > 100 {
		th = 0
	}
	return input, output, th
}

// agentConfig 从完整设置提取引擎所需的精简配置。
func (cfg Settings) agentConfig() agent.Config {
	return agent.Config{
		Language:          cfg.Language,
		CompressThreshold: cfg.CompressThreshold,
		PermissionMode:    cfg.PermissionMode,
		ToolPermissions:   cfg.ToolPermissions,
		DisabledTools:     cfg.DisabledTools,
		VisionModels:      cfg.VisionModels,
		LoopLevel:         cfg.LoopLevel,
		LoopRounds:        cfg.LoopRounds,
		LoopModel:         cfg.LoopModel,
		LoopThinking:      cfg.LoopThinking,
		LoopOutput:        cfg.ModelContexts[cfg.LoopModel].Output,
		ShellName:         shellToolName(),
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

// ToolLabel 返回工具的可读显示名:内置工具取中文名,MCP 工具为「服务 / 工具」;未知工具返回空。
func (a *App) ToolLabel(name string) string { return toolDisplayLabel(name) }

// runAgent 执行一轮 agent 对话(委托 agent.Engine.Run;保留宿主侧入口,便于测试与兼容)。
// 测试手工构造 App 时 engine 可能未初始化,此处懒创建。
func (a *App) runAgent(req StreamRequest, cfg Settings, baseURL, apiKey, model string) {
	if a.engine == nil {
		a.engine = agent.NewEngine(a)
		a.engine.SetBaseContext(a.ctx)
	}
	// 文件/文件夹预处理:只去重与判空,不读内容
	a.prepareFiles(&req)
	// 四类附件的路径清单统一前置到 prompt 最前面(图片/视频的说明也从「后置」改为「前置」)
	attachAttachmentPrefix(&req)
	ws, _ := workspaceFor(req.ConvId)
	config := cfg.agentConfig()
	if req.LoopMode && req.LoopTask != "" {
		config.LoopPersist = func(data []byte) error { return writeLoop(req.ConvId, data) }
	}
	a.engine.Run(req, config, ws, baseURL, apiKey, model)
}

// RegisterBgTask 注册后台任务(工具 handler 经此登记命令工具background 任务)。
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
// name 可以是技能名(new-project),也可以带父技能前缀(coding/new-project)或目录路径。
func (a *App) LoadSkill(ctx context.Context, name, ws string) (string, error) {
	cfg := a.loadSettings()
	want := strings.TrimSpace(name)
	short := want
	if i := strings.LastIndexAny(want, "/\\"); i >= 0 {
		short = want[i+1:]
	}
	disabled := disabledSkillSet(cfg)
	for _, s := range scanSkills(cfg, ws) {
		if s.Name == short || s.Dir == strings.ReplaceAll(want, "\\", "/") {
			if disabled[s.Name] {
				return "", fmt.Errorf("技能 %s 已被用户在设置里停用,请提示用户到 设置 → MCP/SKILLS 开启", s.Name)
			}
			body := loadSkillBody(s.Path)
			if body == "" {
				return "", fmt.Errorf("技能 %s 正文为空", name)
			}
			return body, nil
		}
	}
	return "", fmt.Errorf("未找到技能 %q,可用的技能见 system prompt 索引", name)
}
