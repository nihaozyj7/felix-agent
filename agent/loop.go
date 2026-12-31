package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

/* ---------------- 引擎常量与循环检测 ---------------- */

const (
	// agentToolTime 单个工具执行上限(含命令工具之外的 MCP/内置工具)。
	agentToolTime = 300 * time.Second
	// loopRepeatTimes 「完全重复」连续多少轮判定为循环:工具调用(名称+参数)完全一致,
	// 且工具结果也完全一致——这才是真正陷入死循环的铁证。
	loopRepeatTimes = 4
	// loopSignatureTimes 参数完全相同(结果可能变化)连续多少轮也判定为循环。
	// 阈值远高于 loopRepeatTimes:同名同参但结果在变,通常是正常重试(反复构建、读被改动的文件)。
	loopSignatureTimes = 8
	// modelRetryMax 模型调用失败(网络错误/超时等)时同一轮的最大重试次数。
	modelRetryMax = 3
	// modelRetryBase 模型调用重试的基础退避时长(第 n 次等待 base*2^(n-1))。
	modelRetryBase = time.Second
	// DefaultOutputReserveTokens 输出预留上限:窗口里给「本轮实际输出」留的空间。
	// 不能用模型配置的输出上限直接扣——常见配置 128k,占 380k 窗口的三分之一以上,
	// 会把兜底线(msgBudget)压到窗口 30% 左右,抢在用户设定的压缩阈值(如 70%)之前触发。
	// 实测单轮输出 p50 仅数百 token、p90 不到 1k,16k 足够绝大多数场景;
	// 真出现超长输出,由上游 max_tokens 截断与超窗自救(overflow)兜住。
	DefaultOutputReserveTokens = 16384
	// argFlushChars / argFlushEvery 工具参数增量的上报节流:攒够字符数或隔一小段时间
	// 才发一条 arg_delta(前端只用它给「本次请求速度」累加分子,逐片发是白推事件)。
	argFlushChars = 256
	argFlushEvery = 120 * time.Millisecond
)

// StreamIdleTime 流式响应空闲超时(包级变量便于测试覆盖)。
var StreamIdleTime = 180 * time.Second

// resolveOutputReserve 计算窗口里为本轮输出预留的 token 数:取模型配置的输出上限,
// 并以 DefaultOutputReserveTokens 封顶(负值视为 0,输出上限未配置时不额外预留)。
func resolveOutputReserve(maxOutputTokens int) int {
	if maxOutputTokens < 0 {
		return 0
	}
	if maxOutputTokens > DefaultOutputReserveTokens {
		return DefaultOutputReserveTokens
	}
	return maxOutputTokens
}

// outputLengthMessage 组装「本轮输出达到 max_tokens 上限被截断」的中断文案。
// 前端只把第一行非空文本当提示条标题,其余进「查看详情」,故第一行必须是完整的一句结论。
// 提示语要给出可操作的三条出路(调高输出上限 / 换模型 / 点「继续」原地重试),
// 因为已完成的工具轮次会保留,用户不必从头再来。
func outputLengthMessage(resp *Resp, maxOutput int) string {
	limit := "未设置(由上游默认预算决定)"
	if maxOutput > 0 {
		limit = fmt.Sprintf("%d tokens", maxOutput)
	}
	head := "本轮回复达到输出上限被截断,任务未完成。"
	if strings.TrimSpace(resp.Content) == "" {
		head = "本轮输出预算被耗尽,没有产出任何正文(思考可能已占满全部输出预算)。"
	}
	return strings.Join([]string{
		head,
		"",
		fmt.Sprintf("输出上限:%s;本轮输出 %d tokens(其中思考 %d tokens),输入 %d tokens",
			limit, resp.Usage.CompletionTokens, resp.Usage.ReasoningTokens, resp.Usage.PromptTokens),
		"可调高该模型的输出上限(设置 → 模型列表 → 编辑 → 输出上限),或换用思考更短的模型,",
		"然后点这条消息下方的「继续」重试——已完成的工具步骤都会保留,不必从头再来。",
	}, "\n")
}

// contextOverrides 宿主每轮重读的上下文设置覆盖(见 Host.ContextOverrides)。
type contextOverrides struct {
	inputLimit   int
	outputLimit  int
	thresholdPct float64
}

// resolve 首轮允许请求提供独立预算。某项一旦由设置接管,清空后回到默认值,
// 不能再复用请求开始时可能已包含旧设置的快照。
func (o *contextOverrides) resolve(model string, live contextOverrides) (int, int, float64) {
	if live.inputLimit > 0 {
		o.inputLimit = ResolveContextLimit(model)
	}
	if live.outputLimit > 0 {
		o.outputLimit = 0
	}
	if live.thresholdPct > 0 {
		o.thresholdPct = 70
	}
	input, _, threshold := live.apply(o.inputLimit, 0, o.thresholdPct)
	output := o.outputLimit
	if live.outputLimit > 0 {
		output = live.outputLimit
	}
	return input, output, threshold
}

// apply 把覆盖合并进本轮预算口径:只覆盖 > 0 的项(<= 0 表示用户未单独设置,
// 沿用请求解析值),返回合并后的口径。
func (o contextOverrides) apply(ctxLimit, reservedOutput int, thresholdPct float64) (int, int, float64) {
	if o.inputLimit > 0 {
		ctxLimit = o.inputLimit
	}
	if o.outputLimit > 0 {
		reservedOutput = resolveOutputReserve(o.outputLimit)
	}
	if o.thresholdPct > 0 {
		thresholdPct = o.thresholdPct
	}
	return ctxLimit, reservedOutput, thresholdPct
}

// resolveEstThreshold 把「真实口径」的压缩阈值线折算成估算口径:
// 估算器系统性偏低(bias>1)时阈值线下调,使 estInput > estThreshold 等价于
// 「真实输入 > 窗口 × 阈值%」;bias <= 1(估算不偏低)时保持原值,
// 避免无谓提前触发压缩。
func resolveEstThreshold(thresholdTokens int, bias float64) int {
	if bias > 1 {
		return int(float64(thresholdTokens) / bias)
	}
	return thresholdTokens
}

// compactReason 返回本次压缩的触发原因(写入 ctx,埋点据此区分):
// "threshold" = 达到用户设定的上下文占用阈值;"budget" = 阈值未到、但已触顶
// 可发送预算(窗口 - 输出预留 - 余量),属强制兜底;两者都不满足返回空串。
// 两者同时满足时记 "threshold"(用户设定的规则先生效)。
func compactReason(overThreshold, overBudget bool) string {
	if overThreshold {
		return "threshold"
	}
	if overBudget {
		return "budget"
	}
	return ""
}

// computeMsgBudget 计算「消息部分」可占的 token 预算(估算口径,兜底线用):
// 窗口 - 固定开销(system + 工具 schema) - 输出预留 - 10% 安全余量,
// 再按估算偏差 bias 折算(估算系统性偏低时预算同比缩小,使「估算值 vs 预算」
// 与真实占用一致,见 token_bias.go),最后保底留 20% 窗口给对话,
// 避免固定开销过大时压缩完立刻又超阈值、反复空转。
func computeMsgBudget(ctxLimit, fixedTokens, reservedOutput int, bias float64) int {
	budget := ctxLimit - fixedTokens - reservedOutput - ctxLimit/10
	if bias > 1 {
		budget = int(float64(budget) / bias)
	}
	if floor := ctxLimit / 5; budget < floor {
		budget = floor
	}
	return budget
}

// DecidePermission 权限决策(不含参数):等价于 DecidePermissionArgs(tool, nil, cfg, confirmed),
// 用于不区参数只读性的场景(测试 / 兼容)。
func DecidePermission(tool *Tool, cfg Config, confirmed bool) (bool, string) {
	return DecidePermissionArgs(tool, nil, cfg, confirmed)
}

// DecidePermissionArgs 权限决策:是否允许执行指定工具(返回允许、拒绝原因)。
// 只读工具直接放行(带参数时按 tool.IsReadOnly 判定,如 background 的 read/wait);
// NoConfirm 工具永不询问——其风控在工具内部(命令执行的极危黑名单);
// AlwaysAsk 工具在 auto/ask 模式必须用户确认;
// 其余写工具按全局模式:yolo 放行、auto 放行、ask 需要确认;单工具覆盖
// (cfg.ToolPermissions)优先于全局模式。confirmed 表示该调用 id 是否已被用户确认。
func DecidePermissionArgs(tool *Tool, args json.RawMessage, cfg Config, confirmed bool) (bool, string) {
	if tool.IsReadOnly(args) {
		return true, ""
	}
	if tool.NoConfirm {
		return true, ""
	}
	if tool.AlwaysAsk {
		if confirmed {
			return true, ""
		}
		return false, "always"
	}
	mode := cfg.PermissionMode
	if pv, ok := cfg.ToolPermissions[tool.Name]; ok {
		mode = pv // 单工具覆盖(仅 auto/ask)
	}
	switch mode {
	case "yolo":
		return true, ""
	case "ask":
		if confirmed {
			return true, ""
		}
		return false, "ask"
	default: // auto
		return true, ""
	}
}

// toolRoundFingerprint 计算一轮工具调用的指纹(工具名+参数哈希),用于循环检测。
func toolRoundFingerprint(calls []ToolCall) string {
	if len(calls) == 0 {
		return ""
	}
	var b strings.Builder
	for _, tc := range calls {
		b.WriteString(tc.Function.Name)
		b.WriteByte('(')
		h := fnv.New32a()
		_, _ = h.Write([]byte(tc.Function.Arguments))
		fmt.Fprintf(&b, "%x", h.Sum32())
		b.WriteString(");")
	}
	return b.String()
}

// toolRoundLabel 生成一轮工具调用的可读描述(给用户看的循环提示用),过长截断。
func toolRoundLabel(calls []ToolCall) string {
	parts := make([]string, 0, len(calls))
	for _, tc := range calls {
		args := strings.Join(strings.Fields(tc.Function.Arguments), "")
		if r := []rune(args); len(r) > 80 {
			args = string(r[:80]) + "…"
		}
		if args == "" {
			parts = append(parts, tc.Function.Name)
			continue
		}
		parts = append(parts, tc.Function.Name+" "+args)
	}
	out := strings.Join(parts, " + ")
	if r := []rune(out); len(r) > 160 {
		out = string(r[:160]) + "…"
	}
	return out
}

// resultFingerprint 计算一轮工具执行结果的指纹(按顺序拼接后哈希)。
func resultFingerprint(results []string) string {
	if len(results) == 0 {
		return ""
	}
	h := fnv.New32a()
	for _, r := range results {
		_, _ = h.Write([]byte(r))
		h.Write([]byte{0})
	}
	return fmt.Sprintf("%x", h.Sum32())
}

// loopGuard 循环检测器。
//
// 设计原则:只有「完全重复」才判定为循环——正常开发过程中同名工具被反复调用很常见
// (反复 edit、反复 read 校验、每改一轮就跑一次构建),按工具名跨轮次累计计数会大量误报。
// 因此这里要求:
//  1. 重复必须是**连续**的(中间出现任何不同的调用即归零);
//  2. 主要是「参数与结果都完全一致」连续 loopRepeatTimes 轮(结果不变说明模型在做无用功);
//  3. 参数完全一致但结果在变时,只有连续 loopSignatureTimes 轮才提示(阈值高得多)。
//  4. 交替调用只比较完整周期,参数和结果均不变才提示。
type loopGuard struct {
	recent    []string
	prevSig   string // 上一轮工具调用签名(空表示上一轮没有工具调用)
	prevRes   string // 上一轮结果签名
	sigStreak int    // 签名连续相同的轮数
	resStreak int    // 签名与结果同时连续相同的轮数
}

// observe 记录一轮的工具调用与结果;返回非空提示文案表示应弹窗询问用户。
func (g *loopGuard) observe(calls []ToolCall, results []string) string {
	sig := toolRoundFingerprint(calls)
	if sig == "" { // 本轮没有工具调用:连续计数中断
		*g = loopGuard{}
		return ""
	}
	res := resultFingerprint(results)
	sameSig := sig == g.prevSig
	sameRes := sameSig && res == g.prevRes
	if sameSig {
		g.sigStreak++
	} else {
		g.sigStreak = 1
	}
	if sameRes {
		g.resStreak++
	} else {
		g.resStreak = 1
	}
	g.prevSig, g.prevRes = sig, res
	const maxPeriod = 6
	g.recent = append(g.recent, sig+":"+res)
	if len(g.recent) > maxPeriod*loopRepeatTimes {
		g.recent = g.recent[1:]
	}

	if g.resStreak >= loopRepeatTimes {
		return fmt.Sprintf("同一工具调用已连续 %d 次完全重复(参数与返回结果都相同):%s", g.resStreak, toolRoundLabel(calls))
	}
	if g.sigStreak >= loopSignatureTimes {
		return fmt.Sprintf("同一工具调用已连续 %d 次使用完全相同的参数:%s", g.sigStreak, toolRoundLabel(calls))
	}
	for period := 2; period <= maxPeriod && period*loopRepeatTimes <= len(g.recent); period++ {
		window := g.recent[len(g.recent)-period*loopRepeatTimes:]
		if slices.Equal(window[period:], window[:len(window)-period]) {
			return fmt.Sprintf("最近每 %d 轮的工具参数与结果完全相同，已重复 %d 个周期", period, loopRepeatTimes)
		}
	}
	return ""
}

// reset 用户选择「继续」后重置连续计数,让下一次真正陷入死循环时还能再次提醒。
func (g *loopGuard) reset() {
	*g = loopGuard{}
}

/* ---------------- 主循环 ---------------- */

// resetIndexesAfterCompact 压缩重建 messages 之后,修复所有「按旧序列下标寻址」的
// 跨轮状态(R18)。压缩会插入摘要块、整块删除旧回合,旧下标既可能越界也指向别的消息:
//   - roundMsgStart 记录每轮开始时 messages 的长度,microcompact 靠它划出「最近 K 轮」
//     的边界。压缩即代表上下文刚被大幅清理,直接从当前长度重新起算,让后续若干轮
//     不再改写刚重建的前缀(否则缓存再次整段失效),之后自然重新积累;
//   - lastPromptTokens/lastPromptMsgCount 是「上一轮真实输入」的校准基准,被删掉的
//     部分已不在序列里,继续沿用会把真实水位算得虚高,归零重新校准;
//   - pendingVisionIdx 指向待降级的附图消息,压缩会改变它在序列里的下标:
//     幸存下来的那条要在重建后的 messages 里找回来(它是唯一还带图的工具附图
//     消息,见 lastToolAttachIndex),否则降级再也执行不到,附图的 base64 永久
//     留在上下文里;已被压掉则置 -1 并清掉 pendingImages。
func resetIndexesAfterCompact(messages []map[string]any, roundMsgStart *[]int, lastPromptTokens, lastPromptMsgCount, pendingVisionIdx *int, pendingImages *[]VisionImage) {
	if roundMsgStart != nil {
		*roundMsgStart = []int{len(messages)}
	}
	if lastPromptTokens != nil {
		*lastPromptTokens = 0
	}
	if lastPromptMsgCount != nil {
		*lastPromptMsgCount = 0
	}
	// 只有本来就有待降级附图时才去新序列里找;不能把「没有待降级附图」误当成
	// 要降级最后一条媒体消息(用户自己的附件图不归 pendingVisionIdx 管)。
	relocated := -1
	if pendingVisionIdx != nil && *pendingVisionIdx >= 0 {
		relocated = lastToolAttachIndex(messages)
	}
	if pendingVisionIdx != nil {
		*pendingVisionIdx = relocated
	}
	if pendingImages != nil && relocated < 0 {
		*pendingImages = nil
	}
}

// Run 执行一轮 agent 对话(工具调用循环),通过 host.Emit 推送过程事件。
// ws 为当前对话工作区(宿主解析后传入);结束时发 done 或 error。
func (e *Engine) Run(req StreamRequest, cfg Config, ws string, baseURL, apiKey, model string) {
	e.runWith(e.host, req, cfg, ws, baseURL, apiKey, model, nil)
}

// RunWith 用指定宿主执行一轮对话(引擎自带的取消表与引导表照常复用)。
//
// 协同 agent(见根包 collab_run.go)借用同一个 Engine:外部仍可用 Stop(requestId)
// 取消它、InjectGuidance(convId) 给它投递来信,而事件、工具集与权限询问走它自己的
// 宿主适配 —— 否则协同 agent 的流式事件会推进主对话的气泡。
func (e *Engine) RunWith(host Host, req StreamRequest, cfg Config, ws string, baseURL, apiKey, model string) {
	e.runWith(host, req, cfg, ws, baseURL, apiKey, model, nil)
}

/* emitTerminal 发终态事件(done / error),并把「已经没机会被消费」的引导搭在事件上
 * 一起交回前端。
 *
 * 从前未消费的引导走单独的 guidance_lost 事件,而它由 defer 在 return 之后发出 ——
 * 顺序固定是「done|error → guidance_lost」,前端在 done/error 里就退订了订阅,
 * 于是那段「撤气泡 + 退回排队 + 取回附件」的恢复逻辑成了结构性死代码:
 * error(输出预算耗尽 / 模型连续失败 / 循环检测)与用户停止收尾时,引导已入账却
 * 永远不会被消费,用户看到的是「引导气泡悬空 + 错误气泡」。 */
func (e *Engine) emitTerminal(host Host, req StreamRequest, ev StreamEvent) {
	// 关闭投递入口与取走尾单共用同一把锁，终态之后不再接受新引导。
	e.mu.Lock()
	if e.convStream[req.ConvId] == req.RequestId {
		delete(e.convStream, req.ConvId)
	}
	pending := e.guidance[req.RequestId]
	delete(e.guidance, req.RequestId)
	e.mu.Unlock()
	for _, g := range pending {
		ev.LostGuidance = append(ev.LostGuidance, g.text)
	}
	host.Emit(ev)
}

// runWith 是 Run / RunWith 的共同实现(host 为本轮使用的宿主)。
func (e *Engine) runWith(host Host, req StreamRequest, cfg Config, ws string, baseURL, apiKey, model string, review *reviewSession) {
	// 组装工具 schema:内置 + MCP(已连接),过滤禁用的工具
	disabled := map[string]bool{}
	for _, d := range cfg.DisabledTools {
		disabled[strings.TrimSpace(d)] = true
	}
	// 工具描述精简档位是本次请求的局部决定(不落包级开关):并发跑的协同 agent /
	// 验收会话窗口各不相同,包级开关会被后写者覆盖(见 tool_schema_budget.go)。
	tools := host.ToolSchemas(disabled, model, false)

	// 会话取消(先建:工具执行上下文也挂在此 cancel 下,StopStream 可中断正在执行的工具)
	parent := e.baseCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	e.mu.Lock()
	e.streams[req.RequestId] = cancel
	// 对话 → 正在运行的请求:引导注入按对话寻址
	e.convStream[req.ConvId] = req.RequestId
	alreadyStopped := e.stopped[req.RequestId]
	if alreadyStopped {
		delete(e.stopped, req.RequestId)
	}
	e.mu.Unlock()
	if alreadyStopped {
		cancel()
	}
	defer func() {
		e.mu.Lock()
		delete(e.streams, req.RequestId)
		if e.convStream[req.ConvId] == req.RequestId {
			delete(e.convStream, req.ConvId)
		}
		e.mu.Unlock()
		/* 收尾时仍未消费的引导:已经没有下一次请求可用了,交回宿主,
		 * 否则这条引导会被静默丢弃(用户以为发出去了,模型永远看不到)。
		 * 正常路径下这里已经空了 —— 终态事件发出前会先把它们取走(见 emitTerminal)。 */
		for _, g := range e.takeGuidance(req.RequestId) {
			host.Emit(StreamEvent{Kind: "guidance_lost", ConvId: req.ConvId, RequestId: req.RequestId, Content: g.text, GuidanceID: g.id})
		}
	}()

	// 上下文。验收会话只代理事件，工具仍通过真实宿主访问后台任务、协同等能力。
	system := BuildAgentSystem(cfg, ws, host)
	toolHost := host
	callPrefix := "stream"
	if review != nil {
		system += "\n\n" + review.gate.system
		toolHost = review.Host
		callPrefix = review.prefix
	}
	actx := context.WithValue(ctx, WorkspaceKey, ws)
	actx = context.WithValue(actx, HostKey, toolHost)
	actx = context.WithValue(actx, ConvIdKey, req.ConvId)
	actx = context.WithValue(actx, ChangedFilesKey, &[]string{}) // 本次写操作变更的文件
	/* 请求 id 也要带在 actx 上:宿主侧的压缩过程卡片(虚拟工具段)要按它发事件,
	 * 前端的 chat:stream 处理器按 requestId 过滤 —— 缺了它压缩进度全被丢掉(黑箱)。 */
	actx = context.WithValue(actx, RequestIdKey, req.RequestId)
	runCtx := actx
	actx = context.WithValue(runCtx, ModelKey, model)
	// 本轮模型能否直接看图:决定 view_image 走「附图进上下文」还是「转调读图模型」
	actx = context.WithValue(actx, VisionCapableKey, slices.Contains(cfg.VisionModels, model))

	// 消息序列:早期对话已被压缩为摘要时直接复用(前端 compacted 回传)。
	messages := BuildAgentMessagesWithImages(req.History, req.CompactedSummary, req.CompactedCount, req.Prompt, req.VisionImages)

	// 上下文预算:前端解析模型上下文窗口后传入;0 = 按内置窗口表兜底
	// (与前端 MODEL_CONTEXT_TABLE 同源,见 ResolveContextLimit)
	ctxLimit := req.MaxContextTokens
	if ctxLimit <= 0 {
		ctxLimit = ResolveContextLimit(model)
	}
	// 预算修正:每次请求除消息外还固定携带 system prompt 与工具 schema,
	// 它们同样占用上下文窗口。若只按「消息」估算,阈值判定会严重偏乐观
	// (工作区 MEMORY.md / AGENTS.md 很大时稳定前缀可达数万 token),
	// 表现为「进度条已过压缩阈值,却迟迟不触发压缩,直到超上限报错」。
	if SchemaNeedsCompact(tools, ctxLimit) {
		tools = host.ToolSchemas(disabled, model, true)
	}
	if review != nil {
		review.setTools(tools)
	}
	fixedTokens := estimateTextTokens(system) + EstimateToolSchemasTokens(tools)
	// 输出预留与可发送消息预算(见函数注释)。
	// maxOutputTokens 是「本轮实际下发的 max_tokens」:运行中用户改设置或切模型后
	// 会跟着 ContextOverrides / 模型切换更新,不再一直沿用请求开始时的快照。
	maxOutputTokens := req.MaxOutputTokens
	reservedOutput := resolveOutputReserve(maxOutputTokens)
	var calibration tokenCalibration
	msgBudget := computeMsgBudget(ctxLimit, fixedTokens, reservedOutput, calibration.bias())
	// 压缩阈值(%):请求快照为初值,每轮经宿主重读最新设置覆盖(见 contextOverrides.apply)。
	thresholdPct := cfg.CompressThreshold
	base := contextOverrides{ctxLimit, maxOutputTokens, thresholdPct}

	ctxLogRequest(req, model, ctxLimit, fixedTokens, reservedOutput, msgBudget, thresholdPct, textFingerprint(system))
	var totalUsage Usage
	start := time.Now()
	var firstResp time.Time // 首个内容/工具增量时刻(首字延迟统计)
	logRounds := 0
	var logFail reqFailure // 失败原因(成功结束或用户停止时为空/Kind=canceled)
	defer func() {
		// 用户主动停止:此前没有任何失败记录时才补一条,区分「停止」与「正常结束」
		if logFail.Kind == "" && ctx.Err() != nil {
			logFail = reqFailure{Kind: "canceled", Detail: ctx.Err().Error(), Round: logRounds, Attempt: -1}
		}
		ctxLogRequestEnd(req, logRounds, totalUsage, messages, logFail, time.Since(start).Milliseconds())
	}()

	// 累积所有轮次的正文输出(每轮独立 text 段;最终 done 发送全文拼接)
	var textParts []string
	var thinkParts []string
	lastThinkSeg := ""
	hasOpenThink := false
	lastTextSeg := ""
	hasOpenText := false
	// 本次模型尝试已发往前端的段 id(think/text 段 id 与工具 callId):
	// 尝试失败作废时整体回滚,否则半截内容会残留在气泡里并进入后续历史(见 rollbackAttempt)。
	var attemptSegs []string
	markFirstResp := func() {
		if firstResp.IsZero() {
			firstResp = time.Now()
		}
	}

	// 循环检测:只有「完全重复」(连续同参数 + 同结果)才提示,见 loopGuard 注释。
	guard := &loopGuard{}
	// 本请求内「工具名 + 参数」指纹出现次数(埋点用,见 ctxLogToolCall)。
	toolSeen := map[string]int{}

	// 上下文超限自救是否已用过(连续错误只恢复一次,见 err 处理处的 forced 分支)
	overflowRecovered := false
	// 逐轮记录「本轮开始时 messages 的长度」:旧工具结果微压缩靠它划出
	// 「最近 K 轮」的边界(见 microcompact.go)。历史消息全在 roundMsgStart[0] 之前,
	// 不会被当成可清理对象。
	var roundMsgStart []int
	// 上一轮的真实输入量与「该次请求实际发送的消息条数」:上下文压力的口径要从
	// 「估算器折算」换成真实 prompt_tokens —— 实测估算只有真实的 57% 左右
	// (ratio p50 1.77,见 token_bias.go),按估算判水位会让阈值永远等不到。
	// 上一轮之后新增的消息(工具结果/新用户消息)只能估算,叠加在真实值上。
	lastPromptTokens := 0
	lastPromptMsgCount := 0
	// 待降级的工具附图消息:模型调用成功后把这条消息原地降级为一行占位,
	// 图片的 base64 只活一轮。这三个状态必须跨轮存活 —— 降级发生在
	// 「下一轮调用成功之后」,若在每轮开头重置,pendingVisionIdx 永远是 -1,
	// 降级代码从不执行,附图就一直堆在 messages 里:token 估算按固定值计看不见
	// 这层体积,请求体却随轮数线性膨胀(实测长循环累积几十张 2MB 截图,把网关的
	// 请求体上限撑爆,表现为「跑了几十轮后必然中断」)。
	var (
		pendingVisionIdx = -1
		pendingImages    []VisionImage
	)

	var gate *verification
	if req.LoopMode {
		loopRounds := loopRoundsForLevel(cfg.LoopLevel)
		gate = &verification{
			cfg: cfg, parent: e, persist: cfg.LoopPersist, workspace: ws,
			roundLimit: loopRounds,
			req:        req, host: host,
			system: cfg.prompt("loop_verify", map[string]any{"Level": cfg.LoopLevel, "Rounds": loopRounds}),
			base:   baseURL, key: apiKey,
		}
	}
	failReview := func(err error) {
		if ctx.Err() != nil {
			return
		}
		logFail = reqFailure{Kind: "verification", Detail: err.Error()}
		e.emitTerminal(host, req, StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: "Loop 未通过 · " + err.Error(), Usage: &totalUsage})
	}
	if gate != nil && (req.LoopCheckpoint != "" || req.LoopOriginal != "" || len(req.LoopGuides) > 0) {
		note, err := gate.resume(req.LoopCheckpoint)
		if err != nil {
			failReview(err)
			return
		}
		messages = append(messages, map[string]any{"role": "user", "content": note})
	} else if gate == nil && len(req.LoopGuides) > 0 {
		// 普通模式也会在「继续」时传入气泡已接收的引导。它们不属于工具段，
		// resumeHistory 不会展开；验收模式则已由 gate.resume 一并恢复。
		note := "[恢复中断前已收到的用户引导，按原顺序]\n" + strings.Join(req.LoopGuides, "\n\n")
		messages = MergeAdjacentUsers(append(messages, map[string]any{"role": "user", "content": note}))
	}
	for round := 0; ; round++ {
		if review != nil && review.shouldStop() {
			return
		}
		roundStart := time.Now()
		roundMsgStart = append(roundMsgStart, len(messages))
		// 运行中切换模型:用户在模型下拉里换模型后,下一次模型请求立即改用新模型
		// (工具循环可能跑很久,不能等整条回复结束才生效)。模型一变就必须同步刷新
		// 预算口径与工具 schema —— 沿用旧模型的窗口会把新模型撑爆,工具的自身能力
		// 说明(view_image 附图还是转调读图模型)也会跟着错。
		prevModel, prevLimit := model, ctxLimit
		if switched := host.CurrentModel(req.ConvId); switched != "" && switched != model {
			model = switched
			base.inputLimit, base.outputLimit = ResolveContextLimit(model), 0
			calibration = tokenCalibration{}
			guard.reset()
		}
		in, out, th := host.ContextOverrides(model)
		ctxLimit, maxOutputTokens, thresholdPct = base.resolve(model, contextOverrides{in, out, th})
		reservedOutput = resolveOutputReserve(maxOutputTokens)
		if prevModel != model || prevLimit != ctxLimit {
			lastPromptTokens, lastPromptMsgCount = 0, 0
			// 工具描述精简档位随窗口重算:模型切换或用户改了输入上下文都会改变窗口,
			// 旧的档位不能沿用 —— 窗口变小后 schema 固定开销占比可能超线就该精简,
			// 窗口变大则恢复完整描述。先按完整 schema 重判,再取对应档位的 schema。
			tools = host.ToolSchemas(disabled, model, false)
			if SchemaNeedsCompact(tools, ctxLimit) {
				tools = host.ToolSchemas(disabled, model, true)
			}
			if review != nil {
				review.setTools(tools)
			}
			fixedTokens = estimateTextTokens(system) + EstimateToolSchemasTokens(tools)
			actx = context.WithValue(runCtx, ModelKey, model)
			actx = context.WithValue(actx, VisionCapableKey, slices.Contains(cfg.VisionModels, model))
		}
		msgBudget = computeMsgBudget(ctxLimit, fixedTokens, reservedOutput, calibration.bias())
		if prevModel != model {
			host.Emit(StreamEvent{Kind: "model_switched", ConvId: req.ConvId, RequestId: req.RequestId,
				Model: model, Content: fmt.Sprintf("已切换模型:%s → %s", prevModel, model)})
		}
		// 用户在本轮进行中投递的引导:作为 user 消息追加到消息序列末尾,
		// 本次请求即带上(不打断本轮,已生成内容与工具结果全部保留)。
		if gs := e.takeGuidance(req.RequestId); len(gs) > 0 {
			guard.reset()
			if gate != nil {
				for _, g := range gs {
					gate.guidance = append(gate.guidance, g.text)
				}
				gate.criteria = nil
				gate.lastChecks = nil
				gate.delivering = false
				_ = gate.save()
			}
			for _, g := range gs {
				messages = append(messages, map[string]any{"role": "user", "content": g.text})
				host.Emit(StreamEvent{Kind: "guidance", ConvId: req.ConvId, RequestId: req.RequestId, Content: g.text, GuidanceID: g.id})
			}
		}
		if gate != nil && !gate.released {
			if gate.reviews >= gate.maxRounds() {
				gate.released = true
				_ = gate.save()
			}
			if !gate.released && len(gate.criteria) == 0 {
				gate.selectModel(model, ctxLimit, maxOutputTokens)
				list, err := gate.check(actx, "", &totalUsage)
				if e.hasGuidance(req.RequestId) {
					continue
				}
				if err != nil {
					failReview(err)
					return
				}
				if list != "" {
					messages = append(messages, map[string]any{"role": "user", "content": "[Loop 内部验收清单，以用户原始要求和最新变更为准，标为实证：交付：的操作等待内部交付放行，先完成其余要求；不重复已成功的发布等外部操作]\n" + list})
				}
			}
		}
		// 本轮输入规模的真实口径(上一轮 prompt_tokens + 新增消息估算,见 RealInputTokens),
		// 供微压缩水位线与埋点使用。
		realInput := calibration.realInputTokens(lastPromptTokens, lastPromptMsgCount, messages, fixedTokens)
		// 阈值线(用户设置的压缩阈值 × 完整上下文窗口),微压缩与摘要压缩共用同一条线。
		thresholdTokens := int(float64(ctxLimit) * thresholdPct / 100)
		// 微压缩水位线的防呆下限(窗口的 10%):用户把阈值调到极低时,清理会退化成
		// 「每轮都改写历史前缀」,缓存全线失效,比不清理还贵。摘要压缩仍按用户原值判定。
		pruneThreshold := thresholdTokens
		if floor := ctxLimit / 10; pruneThreshold < floor {
			pruneThreshold = floor
		}
		// 旧工具结果常态化微压缩(水位线驱动):最近 K 轮之外的长工具正文换成一行占位。
		// 不调模型、不删消息结构,一旦清理就「清到底」(minBatch=1,把所有可清的旧结果
		// 一次占位化),而不是每轮啃掉一小批。
		//
		// 触发线用**真实输入水位**而非估算:只有越过用户设置的压缩阈值(与摘要压缩同一条
		// 线)才值得动历史 —— 改写历史前缀会让该轮 prompt cache 从改动处整段按未命中价
		// 重算(最老那条就在 prompt 最前端,于是整段失效)。实测每次清理平均只省 2.4k
		// token(占当时 prompt 的 4%~13%),却带来约 35k token 的全价重算,按 10% 命中
		// 折扣折算亏约 15 倍;水位低于阈值时的清理纯属提前消费(某对话 20 次清理时
		// 压力峰值仅 10%)。滞回由「清到底」实现:清完下一轮真实水位自然落回阈值下。
		if realInput >= pruneThreshold && len(roundMsgStart) > microCompactKeepRounds {
			if n, saved := pruneOldToolResults(messages, roundMsgStart[len(roundMsgStart)-microCompactKeepRounds], 1); n > 0 {
				ctxLogPrune(req, round, realInput, pruneThreshold, n, saved)
				host.Emit(StreamEvent{Kind: "context_compacted", ConvId: req.ConvId, RequestId: req.RequestId,
					Content: fmt.Sprintf("已清理 %d 条旧工具结果(节省约 %d 字符,需要原文可按原参数重新调用)", n, saved), Silent: true})
			}
		}
		// 本轮工具附图:工具经 AttachImage 登记,本轮结束合并成一条 user vision 消息,
		// 下标记进 pendingVisionIdx(跨轮状态,见循环外的声明),下次调用成功后降级。
		var roundImages []VisionImage
		if ctx.Err() != nil {
			return // 用户停止
		}
		// 每轮工具调用前闭合正文段
		closeTextSeg := func() {
			if hasOpenText {
				host.Emit(StreamEvent{Kind: "text_end", ConvId: req.ConvId, RequestId: req.RequestId, SegId: lastTextSeg, Round: round})
				hasOpenText = false
			}
		}
		// 上下文预算检查:每轮调用前估算一次;超过阈值才触发摘要压缩(低频)。
		// 阈值口径:当前实际输入(固定开销 + 消息估算)占「完整上下文窗口」的比例,
		// 不以扣掉输出预留/安全余量/估算偏差后的消息预算为分母——那样 1M 窗口里
		// 只用掉三成就会触发压缩,用户设的 70% 形同虚设。
		// 判定要先把阈值线折算成「估算口径」:估算器对代码/JSON/工具结果系统性偏低
		// (实测 ratio p50 1.47、p90 2.01,见 token_bias.go),直接比较会让阈值永远
		// 等不到——估算 266k(70%)时真实输入已经 390k~560k,早已越过 380k 窗口。
		// 展示/埋点仍用真实口径的 thresholdTokens,前端刻度落在用户设置的百分比上。
		// 安全兜底:prompt 仍不能超过可发送预算 msgBudget(窗口 - 输出预留 - 余量),
		// 超过即强制压缩一次,避免上游返回 context length 错误。
		estMsgs := EstimateMessagesTokens(messages)
		estInput := estMsgs + fixedTokens
		estThreshold := resolveEstThreshold(thresholdTokens, calibration.bias())
		overThreshold := estInput > estThreshold
		overBudget := estMsgs > msgBudget
		if overThreshold || overBudget {
			// 触发原因:阈值触发(用户设定)与兜底触发(可发送预算触顶)要分开记,
			// 否则日志里都写 "threshold",看不出兜底线抢在阈值之前生效。
			// 压缩目标(消息维度 token)= 阈值线扣掉固定开销,且不超过可发送预算
			compactTarget := estThreshold - fixedTokens
			if compactTarget > msgBudget {
				compactTarget = msgBudget
			}
			if compactTarget < 0 {
				compactTarget = 0
			}
			// 压缩上下文挂在 actx 上:它带着本轮模型(ModelKey),摘要模型未配置时
			// 宿主可退回当前对话模型,而不是退化成「直接丢弃旧历史」。
			ctxThreshold := WithCompactThreshold(WithCompactReason(WithCompactRound(actx, round), compactReason(overThreshold, overBudget)), compactTarget)
			if removed, covered, summary := host.Compact(ctxThreshold, req.ConvId, baseURL, apiKey, &messages, compactTarget); removed > 0 {
				// 压缩会删旧消息重建 messages,此前记下的按下标寻址的状态随之失效
				// (微压缩轮次边界、真实水位校准基准、待降级附图下标),统一重置(R18)。
				resetIndexesAfterCompact(messages, &roundMsgStart, &lastPromptTokens, &lastPromptMsgCount, &pendingVisionIdx, &pendingImages)
				// 消息列表已被改写,上面的估算作废,按压缩后的规模重算
				estMsgs = EstimateMessagesTokens(messages)
				note := ",旧对话已摘要化"
				if summary == "" {
					note = "(摘要生成失败,旧消息已直接丢弃;可检查「标题生成模型」或当前模型是否可用)"
					if covered == 0 {
						note = "(仅清理旧工具结果,完整输出可按路径 read 取回)"
					}
				}
				host.Emit(StreamEvent{Kind: "context_compacted", ConvId: req.ConvId, RequestId: req.RequestId,
					Content:      fmt.Sprintf("上下文已压缩:清理 %d 条旧消息%s", removed, note),
					Summary:      summary,
					CoveredCount: covered,
					Silent:       true})
			}
		}
		// 摘要可能不足以回到预算内。只额外清理当前批次之前的旧结果,
		// 保留刚得到的工具证据;估算仍偏高时由服务端判定,不循环生成摘要。
		if estMsgs > msgBudget {
			end := len(messages)
			for end > 0 && (messages[end-1]["role"] == "tool" || messages[end-1]["role"] == "user") {
				end--
			}
			if n, saved := pruneOldToolResults(messages, end, 1); n > 0 {
				ctxLogPrune(req, round, realInput, pruneThreshold, n, saved)
				estMsgs = EstimateMessagesTokens(messages)
				host.Emit(StreamEvent{Kind: "context_compacted", ConvId: req.ConvId, RequestId: req.RequestId,
					Content: fmt.Sprintf("仍超发送预算，已进一步清理 %d 条旧工具结果", n), Silent: true})
			}
		}
		// 本轮实际发送量的估算(system + 工具 schema + 消息),用于校准估算器。
		// 复用上面的 estMsgs:没有压缩时它就是同一份输入的估算结果,
		// 重算一遍只是白烧 CPU(20 万字符量级时单次数百微秒~毫秒)。
		estForCall := estMsgs + fixedTokens
		// 请求体体积护栏:附图以 base64 data URI 内联在消息里,token 估算按固定值
		// 计完全看不见这层体积(一张 1.5MB 截图 ≈ 2MB 请求体),只有真实序列化才知道。
		// 即便「媒体只活一轮」已生效,单轮内并行调用多个截图/读图工具也可能一次塞进
		// 十几张图。越过上限就把最老的媒体消息降级为占位(保留最近一条),否则会被
		// 上游/网关的请求体上限拒绝(网关 32MB 处截断后还会报成 "missing model field",
		// 极难定位)。
		if hasVisionContent(messages) {
			if before := PayloadBytes(messages); before > maxRequestPayloadBytes {
				trimmed := 0
				for before > maxRequestPayloadBytes && degradeOldestVisionMessage(messages, 1) {
					trimmed++
					before = PayloadBytes(messages)
				}
				if trimmed > 0 {
					estMsgs = EstimateMessagesTokens(messages)
					estForCall = estMsgs + fixedTokens
					ctxLogMediaTrim(req, round, trimmed, before)
					host.Emit(StreamEvent{Kind: "context_compacted", ConvId: req.ConvId, RequestId: req.RequestId,
						Content: fmt.Sprintf("请求体过大,已移除 %d 条历史附图(需要时重新调用工具查看)", trimmed), Silent: true})
				}
			}
		}
		// 记录上下文压力(0~1):宿主据此缩放工具结果回填的预览长度,
		// 上下文紧张时少回填细节,宽松时给足线索(见根包 dynamicPreviewChars)。
		// 压力随 actx 传递(请求级),不写包级全局量:并发的协同 agent / 验收会话
		// 各有各的压力,不会互相把对方的回填量压短。
		pressure := 0.0
		if msgBudget > 0 {
			pressure = clampPressure(float64(estMsgs) / float64(msgBudget))
		}
		actx := WithContextPressure(actx, pressure) // 本轮局部派生,不能逐轮嵌套
		// 模型调用失败自动重试:网络波动/空闲超时等瞬时故障不直接中断任务,
		// 指数退避后重试同一轮;全部失败才上报错误退出。
		var resp *Resp
		var err error
		attemptsMade := 0 // 本轮实际发起的模型调用次数(含失败尝试),失败埋点用
		ctxLogRound(req, round, len(messages), estMsgs, estForCall, msgBudget, len(tools), thresholdTokens-fixedTokens, estThreshold-fixedTokens, realInput, pressure)
		host.Emit(StreamEvent{Kind: "ctx_budget", ConvId: req.ConvId, RequestId: req.RequestId, Model: model, CtxLimit: ctxLimit, CtxFixed: fixedTokens, CtxBudget: msgBudget, CtxTrigger: thresholdTokens, CtxEst: estMsgs, CtxPressure: pressure})
		// rollbackAttempt 撤回本次失败尝试已推送的段(思考/正文/工具占位),并清掉段状态。
		// 只在该尝试真正作废时调用:重试、超限重试、最终失败;用户主动停止与
		// finish_reason=length 保留已生成内容(前者是用户选择,后者要用户调高上限后继续)。
		rollbackAttempt := func() {
			if len(attemptSegs) > 0 {
				host.Emit(StreamEvent{Kind: "rollback", ConvId: req.ConvId, RequestId: req.RequestId,
					SegIds: attemptSegs, Round: round})
				attemptSegs = nil
			}
			lastThinkSeg, lastTextSeg = "", ""
			hasOpenThink, hasOpenText = false, false
		}
		for attempt := 0; ; attempt++ {
			if attempt > 0 {
				if ctx.Err() != nil {
					return // 用户停止
				}
				// 上次失败尝试的残留段整体回滚(失败前可能已吐出半截思考/正文/工具占位),
				// 重试内容以新段呈现,不与失败尝试混在同一气泡或历史里
				rollbackAttempt()
				host.Emit(StreamEvent{Kind: "model_retry", ConvId: req.ConvId, RequestId: req.RequestId,
					Content: fmt.Sprintf("模型调用失败(%v),正在重试(%d/%d)", err, attempt, modelRetryMax)})
				// 可取消退避:等待期间用户停止则立即返回
				timer := time.NewTimer(modelRetryBase << (attempt - 1))
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return
				}
			}
			attStart := time.Now()
			attemptsMade = attempt + 1
			attemptSegs = nil       // 新尝试重新记账,回滚只涉及本次尝试产生的段
			attFirstMs := int64(-1) // 本次尝试首字延迟(负数 = 全程没收到任何增量)
			attThink, attText, attTools := 0, 0, 0
			/* 工具参数增量按批节流上报(前端只用来给「本次请求速度」计数,
			 * 逐片发只会白推事件):攒够 argFlushChars 或隔 argFlushEvery 发一次。 */
			argPending, argLastAt := 0, attStart
			flushArgs := func() {
				if argPending == 0 {
					return
				}
				host.Emit(StreamEvent{Kind: "arg_delta", ConvId: req.ConvId, RequestId: req.RequestId,
					Chars: argPending, Round: round})
				argPending, argLastAt = 0, time.Now()
			}
			markAtt := func() {
				if attFirstMs < 0 {
					attFirstMs = time.Since(attStart).Milliseconds()
				}
			}
			traceCtx := withModelTrace(ctx, req, round, attempt, model, attStart)
			lastThinkMs := int64(-1)
			resp, err = StreamLLM(traceCtx, host.HTTPClient(), baseURL, apiKey, model, system, messages, tools, req.Thinking, maxOutputTokens, round, attempt, StreamIdleTime,
				// 思考段:段 id 变化即新段(think_begin + 首个增量),其余为增量
				func(segId, delta string) {
					markFirstResp()
					markAtt()
					lastThinkMs = time.Since(attStart).Milliseconds()
					attThink += utf8.RuneCountInString(delta)
					if segId != lastThinkSeg {
						host.Emit(StreamEvent{Kind: "think_begin", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Round: round})
						lastThinkSeg = segId
						hasOpenThink = true
						attemptSegs = append(attemptSegs, segId)
					}
					host.Emit(StreamEvent{Kind: "think_delta", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Delta: delta, Round: round})
				},
				// 思考段闭合:正文开始或本轮流结束
				func(segId string) {
					if hasOpenThink {
						host.Emit(StreamEvent{Kind: "think_end", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Round: round})
						hasOpenThink = false
					}
				},
				// 正文段:段 id 变化即新段(text_begin + 首个增量)
				func(segId, delta string) {
					markFirstResp()
					markAtt()
					attText += utf8.RuneCountInString(delta)
					if segId != lastTextSeg {
						host.Emit(StreamEvent{Kind: "text_begin", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Round: round})
						lastTextSeg = segId
						hasOpenText = true
						attemptSegs = append(attemptSegs, segId)
					}
					host.Emit(StreamEvent{Kind: "text_delta", ConvId: req.ConvId, RequestId: req.RequestId, SegId: segId, Delta: delta, Round: round})
				},
				// 工具名在流中一出现即显示到工具条(转圈表示执行中)
				func(index int, name string) {
					markFirstResp()
					markAtt()
					attTools++
					callId := fmt.Sprintf("%s-%d-%d", callPrefix, round, index)
					attemptSegs = append(attemptSegs, callId)
					host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
						CallId: callId, Tool: name, ToolLabel: host.ToolLabel(name), Round: round})
				},
				// 工具参数增量:前端拿它把参数算进「本次请求速度」的分子。
				// 参数是模型输出的大头之一(write 整文件正文、长 JSON),不算进去
				// 那几秒的速度读数会掉到很低,看起来就是在闪。前端只要长度,
				// 所以按批节流上报,不逐片发。
				func(chars int) {
					argPending += chars
					if argPending >= argFlushChars || time.Since(argLastAt) >= argFlushEvery {
						flushArgs()
					}
				},
			)
			flushArgs()
			// 网关可能直接关流而 scanner 不报错。主任务与验收都在这里重试，
			// 不能把半截答复交给验收、解析半截验收 JSON 或执行未收完的工具调用。
			// 兼容仅给 finish_reason 或仅给 [DONE] 的上游（思考不算答复）。
			if err == nil && resp.FinishReason == "" {
				switch {
				case !resp.StreamDone:
					err = fmt.Errorf("响应流提前断开(未收到结束标记)")
				case len(resp.ToolCalls) == 0 && strings.TrimSpace(resp.Content) == "":
					err = fmt.Errorf("响应流提前断开(收到结束标记但没有正文或工具调用)")
				}
			}
			// 每次尝试(成功与失败)都落一条诊断埋点:失败时,"等了多久、有没有收到
			// 首字、吐了多少字才断"是区分网络/网关/上游的关键证据,只靠 request_end
			// 的总耗时反推不出来。
			finish := ""
			if resp != nil {
				switch {
				case resp.FinishReason != "":
					finish = resp.FinishReason
				case resp.StreamDone:
					finish = "done"
				}
			}
			ctxLogModelAttempt(req, round, attempt, time.Since(attStart).Milliseconds(), attFirstMs,
				attThink, attText, attTools, finish, classifyLLMError(err), errText(err), lastThinkMs)
			if err == nil {
				break
			}
			// 上下文超限不是瞬时故障(重试必然同样失败),直接跳出交给自救逻辑
			if IsContextOverflowError(err) {
				break
			}
			// 长思考后断流同样可以恢复。只按尝试次数封顶，不按耗时提前放弃。
			if attempt >= modelRetryMax {
				err = fmt.Errorf("%w（本轮已重试 %d 次仍失败）", err, attempt)
				break
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			// 上下文超限自救:估算没到阈值、上游却判定超窗(用户填的窗口偏大/网关裁剪),
			// 强制压缩到目标 50% 后重试同一轮。成功响应前只自救一次,避免反复空转。
			// Compact 的目标是 ctxLimit×60%,故传 5/6 的消息预算即压到 50%。
			if !overflowRecovered && IsContextOverflowError(err) {
				overflowRecovered = true
				// 超限尝试若已吐出半截内容(罕见:网关中途报超窗)也一并回滚
				rollbackAttempt()
				forced := msgBudget * 5 / 6
				ctxOverflow := WithCompactReason(WithCompactRound(actx, round), "overflow")
				beforeRecovery := EstimateMessagesTokens(messages)
				if removed, covered, summary := host.Compact(ctxOverflow, req.ConvId, baseURL, apiKey, &messages, forced); removed > 0 {
					resetIndexesAfterCompact(messages, &roundMsgStart, &lastPromptTokens, &lastPromptMsgCount, &pendingVisionIdx, &pendingImages)
					host.Emit(StreamEvent{Kind: "context_compacted", ConvId: req.ConvId, RequestId: req.RequestId,
						Content:      fmt.Sprintf("上下文超出模型窗口,已强制压缩 %d 条旧消息", removed),
						Summary:      summary,
						CoveredCount: covered,
						Silent:       true})
					if EstimateMessagesTokens(messages) < beforeRecovery {
						ctxLogOverflow(req, round, true)
						continue
					}
				}
				// R14 兜底:压缩一条也没删掉(整段对话就是一个超长单回合,没有可整块
				// 移除的旧回合)时,退回强制 microcompact —— 把旧工具结果正文全面占位化
				// (连最近轮次也清,宁可牺牲原文也不能让本轮直接 400 失败),再重试同一轮。
				// 这不是「压缩」而是「抢救」:连续错误只抢救一次。
				if pruned, saved := pruneOldToolResults(messages, len(messages), 1); pruned > 0 {
					ctxLogPrune(req, round, realInput, pruneThreshold, pruned, saved)
					resetIndexesAfterCompact(messages, &roundMsgStart, &lastPromptTokens, &lastPromptMsgCount, &pendingVisionIdx, &pendingImages)
					host.Emit(StreamEvent{Kind: "context_compacted", ConvId: req.ConvId, RequestId: req.RequestId,
						Content: fmt.Sprintf("上下文超出模型窗口,已强制清理 %d 条旧工具结果(节省约 %d 字符)", pruned, saved), Silent: true})
					if EstimateMessagesTokens(messages) < beforeRecovery {
						ctxLogOverflow(req, round, true)
						continue
					}
				}
				// 连工具结果都没得清:明确告知根因,不再是笼统的「模型调用失败」,
				// 同时落一条 recovered=false 的埋点,便于事后统计「超窗且无法自救」的发生率。
				ctxLogOverflow(req, round, false)
				msg := "上下文超出模型窗口,且已无可压缩内容或压缩后输入未缩小(可尝试新建对话,或减少附件/记忆/工具结果的体积)"
				e.emitTerminal(host, req, StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: msg})
				logFail = reqFailure{Kind: classifyLLMError(err), Detail: msg, Round: round, Attempt: attemptsMade}
				return
			}
			// 重试耗尽(或被判定为不可重试):最后一次失败尝试的半截内容同样回滚,
			// 不让它留在气泡里冒充回复或混进后续上下文
			rollbackAttempt()
			e.emitTerminal(host, req, StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: "模型调用失败:" + err.Error()})
			logFail = reqFailure{Kind: classifyLLMError(err), Detail: err.Error(), Round: round, Attempt: attemptsMade}
			return
		}
		overflowRecovered = false
		// 用真实 usage 校准估算器:本轮实际发送量的估算 vs prompt_tokens。
		// 带图请求跳过(图片按固定估值计,与真实差异过大,会污染校准)。
		if !hasVisionContent(messages) {
			calibration.calibrate(estForCall, resp.Usage.PromptTokens)
		}
		// 记录本轮真实输入量与「本次请求实际发送的消息条数」,作为下一轮真实口径的基准
		// (见 RealInputTokens)。带图轮次照常沿用:图片按固定估值计入 prompt_tokens,
		// 工具附图在成功后被占位,届时再清掉失效基准。
		lastPromptTokens = resp.Usage.PromptTokens
		lastPromptMsgCount = len(messages)
		// 图片只存活一轮:本次调用成功后立刻把附图消息原地降级为一行占位,
		// 图片内容与地址都不再占用上下文(路径仍留在 tool_calls 的调用参数里,
		// 模型需要再看时照原参数重调 view_image)。
		// 调用失败重试期间保留图片(重试那一轮仍然需要它)。
		if pendingVisionIdx >= 0 && pendingVisionIdx < len(messages) {
			messages[pendingVisionIdx] = visionImagePlaceholder()
			lastPromptTokens, lastPromptMsgCount = 0, 0
			pendingVisionIdx = -1
			pendingImages = nil
		}
		totalUsage.PromptTokens += resp.Usage.PromptTokens
		totalUsage.CompletionTokens += resp.Usage.CompletionTokens
		totalUsage.CacheHitTokens += resp.Usage.CacheHitTokens
		totalUsage.CacheMissTokens += resp.Usage.CacheMissTokens
		totalUsage.ReasoningTokens += resp.Usage.ReasoningTokens
		if resp.Content != "" {
			textParts = append(textParts, resp.Content)
		}
		if resp.Reasoning != "" {
			thinkParts = append(thinkParts, resp.Reasoning)
		}

		// 每轮工具调用结束立即上报本轮用量
		host.Emit(StreamEvent{Kind: "usage", ConvId: req.ConvId, RequestId: req.RequestId, Usage: &resp.Usage})
		logRounds = round + 1
		llmMs := time.Since(roundStart).Milliseconds()
		ctxLogLLM(req, round, estForCall, resp.Usage, resp.FinishReason, len(resp.ToolCalls), llmMs)
		// 本轮正文先闭合(无论下面走 length 报错、无工具收尾还是执行工具)
		closeTextSeg()

		/* 输出预算耗尽(finish_reason=length):上游是「max_tokens 用完才停」,
		 * 不是模型说完了。以前只在「无工具调用」分支判断,带 tool_calls 的截断
		 * (write 大文件时参数只写了一半)会被跳过检查、拿半截参数去执行工具。
		 * 必须在工具调用分支之前统一判定:已生成内容全部保留,发 error 让用户
		 * 调高输出上限后点「继续」原地重试;不自动重试。 */
		if resp.FinishReason == "length" {
			msg := outputLengthMessage(resp, maxOutputTokens)
			e.emitTerminal(host, req, StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId, Error: msg})
			logFail = reqFailure{Kind: "output_length",
				Detail: fmt.Sprintf("finish_reason=length(completion=%d, reasoning=%d, maxOutput=%d)",
					resp.Usage.CompletionTokens, resp.Usage.ReasoningTokens, maxOutputTokens),
				Round: round, Attempt: attemptsMade}
			return
		}

		if review != nil {
			if len(resp.ToolCalls) == 0 {
				// 只解析最后一轮，不能把工具调用前的说明拼进 JSON。
				review.output = resp.Content
				return
			}
			if review.shouldStop() {
				return
			}
		}

		// 无工具调用 → 可能结束
		if len(resp.ToolCalls) == 0 {
			closeTextSeg()

			// 用户在模型输出期间投递了引导:本轮答复只是中间产物,留作 assistant
			// 消息后继续跑同一任务(引导由下一轮开头的 drain 追加进消息序列)。
			feedback := ""
			// 轮次用尽后已放行的验收不再参与，主 Agent 的候选答复直接交付（见 loop_verify 提示词）。
			if gate != nil && !gate.released && !e.hasGuidance(req.RequestId) {
				if ctx.Err() != nil {
					return
				}
				if strings.TrimSpace(resp.Content) == "" || (resp.FinishReason != "" && resp.FinishReason != "stop") {
					failReview(fmt.Errorf("未获得正常结束的候选答复"))
					return
				}
				var reviewErr error
				gate.selectModel(model, ctxLimit, maxOutputTokens)
				feedback, reviewErr = gate.check(actx, resp.Content, &totalUsage)
				if ctx.Err() != nil {
					return
				}
				if e.hasGuidance(req.RequestId) {
					feedback = ""
				} else if reviewErr != nil {
					failReview(reviewErr)
					return
				}
			}
			if ctx.Err() == nil && (feedback != "" || e.hasGuidance(req.RequestId)) {
				if strings.TrimSpace(resp.Content) != "" || resp.Reasoning != "" {
					assistantMsg := map[string]any{"role": "assistant", "content": resp.Content}
					if resp.Reasoning != "" {
						assistantMsg["reasoning_content"] = resp.Reasoning
					}
					messages = append(messages, assistantMsg)
				}
				if gate != nil {
					textParts = nil
				}
				if feedback != "" {
					messages = append(messages, map[string]any{"role": "user", "content": "[Loop 内部反馈，不是新增用户要求] 继续修复或提供可核实反证，保持已通过功能；不要重复已成功的发布、推送等外部操作。再次提交完整答复。\n" + feedback})
				}
				continue
			}

			content := strings.Join(textParts, "\n\n---\n\n")
			if strings.TrimSpace(content) == "" {
				content = "(模型未返回内容)"
			}
			// 变更文件不再自动罗列:交付什么由模型用 show_files 决定(见 tools_extra.go)
			firstMs := int64(0)
			if !firstResp.IsZero() {
				firstMs = firstResp.Sub(start).Milliseconds()
			}
			if gate != nil {
				gate.clear()
			}
			e.emitTerminal(host, req, StreamEvent{
				Kind: "done", ConvId: req.ConvId, RequestId: req.RequestId,
				Content: content, ThinkContent: strings.Join(thinkParts, ""), Usage: &totalUsage,
				FirstMs: firstMs,
				TotalMs: time.Since(start).Milliseconds(),
			})
			return
		}
		// 本轮有工具调用:正文段先闭合
		closeTextSeg()

		// 组装 assistant 消息(带 tool_calls);thinking 模型要求完整回传 reasoning_content
		assistantMsg := map[string]any{"role": "assistant", "content": resp.Content}
		if resp.Reasoning != "" {
			assistantMsg["reasoning_content"] = resp.Reasoning
		}
		tcs := append(make([]ToolCall, 0, len(resp.ToolCalls)), resp.ToolCalls...)
		assistantMsg["tool_calls"] = tcs
		messages = append(messages, assistantMsg)

		// 逐个执行工具(事件 CallId 用 stream-<round>-<idx>;发给模型的 tool_call_id 用真实 tc.ID,
		// 缺失/重复的已由 StreamLLM 的 normalizeToolCallIDs 合成唯一 id)
		// roundResults 收集本轮各工具的结果文本,供循环检测判断「结果是否也完全一致」。
		roundResults := make([]string, 0, len(resp.ToolCalls))
		// 本轮耗时分段:工具自身执行 vs 权限确认等待(见 ctxLogRoundEnd)
		var roundToolMs, roundAskMs int64
		// 同轮只读工具并行预取:见 agent/parallel.go。事件与消息仍由下面的循环
		// 按 calls 顺序产生,快的先启动但结果按原顺序回填。结果通道按下标索引
		// (不按模型给的 tool_call.id,空/重复 id 会串结果,见 normalizeToolCallIDs)。
		prefetched := map[int]chan prefetchResult{}
		for idx, tc := range resp.ToolCalls {
			if ctx.Err() != nil || (review != nil && review.shouldStop()) {
				return
			}
			// 只预取「从当前调用开始、连续的一段」只读调用:前面的写/命令
			// 已经按顺序执行完,不会让后面的 read 抢到它前面。
			if _, ok := prefetched[idx]; !ok && parallelSafeTool(tc.Function.Name) {
				for i, ch := range prefetchReadOnly(host, actx, callPrefix, req.RequestId, round, resp.ToolCalls[idx:], cfg, disabled, idx) {
					prefetched[i] = ch
				}
			}
			callId := fmt.Sprintf("%s-%d-%d", callPrefix, round, idx)
			toolName := tc.Function.Name
			argsRaw := json.RawMessage(tc.Function.Arguments)
			if len(argsRaw) == 0 || string(argsRaw) == "null" {
				argsRaw = json.RawMessage("{}")
			}
			// 参数指纹 + 重复计数:同一请求内「同工具同参数」被调用了多少次。
			// dup > 0 是循环/误用的直接信号,也是「旧结果被压缩掉后重跑命令」的证据。
			argHash := argFingerprint(toolName, argsRaw)
			dupCount := toolSeen[argHash]
			toolSeen[argHash]++
			toolStart := time.Now()

			// 权限
			tool, found := host.FindTool(toolName)
			if !found {
				// 未知工具:反馈给模型
				host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Args: tc.Function.Arguments, Round: round})
				host.Emit(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Error: "未知工具"})
				messages = append(messages, map[string]any{
					"role": "tool", "tool_call_id": tc.ID, "content": "错误:未知工具 " + toolName,
				})
				roundResults = append(roundResults, "错误:未知工具 "+toolName)
				ctxLogToolCall(req.ConvId, req.RequestId, round, toolName, argHash, dupCount, 0, 0, true)
				continue
			}
			// 禁用工具检查
			if disabled[toolName] {
				host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, ToolLabel: host.ToolLabel(toolName), Args: tc.Function.Arguments, Round: round})
				host.Emit(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Error: "工具已被禁用"})
				messages = append(messages, map[string]any{
					"role": "tool", "tool_call_id": tc.ID, "content": "错误:工具 " + toolName + " 已被禁用,请勿调用",
				})
				roundResults = append(roundResults, "错误:工具已被禁用")
				ctxLogToolCall(req.ConvId, req.RequestId, round, toolName, argHash, dupCount, 0, 0, true)
				continue
			}
			// 权限(confirmed 由 ToolAskConfirmed 消费一次,后续判断复用同一结果)
			ws := Workspace(actx)
			confirmed := host.ToolAskConfirmed(callId)
			allowed, why := DecidePermissionArgs(tool, argsRaw, cfg, confirmed)
			// 工作区外写入:任何权限模式下都要用户确认一次
			// (对话开启「自动批准」时,前端会自动应答该确认条)
			outsideTarget := host.OutsideWriteTarget(toolName, argsRaw, ws)
			if outsideTarget != "" && !confirmed {
				allowed, why = false, "outside"
			}
			delivery := (gate != nil || review != nil) && deliveryOperation(toolName, cfg.ShellName, argsRaw)
			if delivery && (review != nil || (gate != nil && !gate.released && !gate.delivering && gate.hasDelivery())) {
				host.Emit(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId, CallId: callId, Tool: toolName, Error: "Loop 尚未放行交付"})
				messages = append(messages, map[string]any{"role": "tool", "tool_call_id": tc.ID, "content": "Loop 尚未放行交付，交付操作仅由主 Agent 获准后执行，勿绕过。"})
				continue
			}
			if delivery && (allowed || why == "ask" || why == "always" || why == "outside") {
				allowed = host.AskTool(ctx, StreamEvent{ConvId: req.ConvId, RequestId: req.RequestId, CallId: callId}, "loop_delivery", toolName+" "+tc.Function.Arguments)
				why = "delivery"
			}
			if !allowed && (why == "ask" || why == "always" || why == "outside") {
				host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, ToolLabel: host.ToolLabel(toolName), Args: tc.Function.Arguments, Round: round})
				allowed = host.AskTool(ctx, StreamEvent{
					Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId, CallId: callId,
				}, toolName, tc.Function.Arguments)
			}
			if !allowed {
				host.Emit(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
					CallId: callId, Tool: toolName, Error: "用户拒绝"})
				messages = append(messages, map[string]any{
					"role": "tool", "tool_call_id": tc.ID, "content": "错误:用户拒绝了该工具调用",
				})
				roundResults = append(roundResults, "错误:用户拒绝")
				roundAskMs += time.Since(toolStart).Milliseconds()
				ctxLogToolCall(req.ConvId, req.RequestId, round, toolName, argHash, dupCount,
					time.Since(toolStart).Milliseconds(), 0, true)
				continue
			}

			// 执行(tool_begin 幂等:流中已上报工具名,这里补全参数)
			host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
				CallId: callId, Tool: toolName, ToolLabel: host.ToolLabel(toolName), Args: tc.Function.Arguments, Round: round})
			// 执行。自带超时的工具(命令执行)由自己控制超时,agent 层不额外套 300s 硬超时。
			toolCtx := actx
			tCancel := func() {}
			if !tool.NoTimeout {
				toolCtx, tCancel = context.WithTimeout(actx, agentToolTime)
			}
			// 注入工具调用上下文(ask_user 发表单/阻塞需要 callId、requestId)
			toolCtx = context.WithValue(toolCtx, CallIdKey, callId)
			toolCtx = context.WithValue(toolCtx, RequestIdKey, req.RequestId)
			// view_image 等工具把图片登记到本轮收集器(工具调用结束后统一附图)
			toolCtx = context.WithValue(toolCtx, AttachImagesKey, &roundImages)
			// show_files 等交付类工具把要展示的文件登记到「本次调用」的收集器
			// (附件挂在本次 tool_result 事件上,前端渲染成一张文件卡片)
			var callFiles []Attachment
			toolCtx = context.WithValue(toolCtx, AttachFilesKey, &callFiles)
			// 工作区外写入已获用户确认:标记放行,写工具据此跳过工作区归属校验
			if outsideTarget != "" {
				toolCtx = context.WithValue(toolCtx, OutsideWriteKey, true)
			}
			execStart := time.Now()
			imageStart := len(roundImages)
			var result string
			var err error
			// execMs 只记工具自身的真实执行耗时:预取路径取预取 goroutine 的实测值
			// (pr.ms),不能拿主循环读 channel 的残余等待冒充——那会让最慢的那几个
			// read/grep 在埋点里显示成「执行很快」,把耗时错误归因到模型头上。
			var execMs int64
			if ch, ok := prefetched[idx]; ok {
				pr := <-ch
				result, err = pr.result, pr.err
				execMs = pr.ms
			} else {
				result, err = host.ExecuteTool(toolCtx, toolName, argsRaw)
				execMs = time.Since(execStart).Milliseconds()
			}
			tCancel()
			askMs := execStart.Sub(toolStart).Milliseconds()
			roundToolMs += execMs
			roundAskMs += askMs
			// 分段耗时:toolStart→execStart 是权限判定 + 等用户确认,execStart 之后是工具自身
			ctxLogToolCall(req.ConvId, req.RequestId, round, toolName, argHash, dupCount, askMs, execMs, err != nil)

			ev := StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
				CallId: callId, Tool: toolName, ToolLabel: host.ToolLabel(toolName), Result: result, Round: round}
			// 交付类工具(show_files)展示的文件:只在成功时附带,失败的错误卡不展示文件
			if err == nil && len(callFiles) > 0 {
				ev.Attachments = callFiles
			}
			if err != nil {
				ev.Error = err.Error()
				ev.Result = "错误: " + err.Error()
			}
			evidencePrefix := ""
			if review != nil {
				roundImages, evidencePrefix = review.collect(tool, toolName, argsRaw, &ev, roundImages, imageStart)
			}
			host.Emit(ev)
			// 回填给模型的工具结果:价值分级 + 落盘 + 预览
			feedText := result
			if ev.Error != "" {
				feedText = ev.Result
			}
			if gate != nil {
				if affectsEvidence(tool, toolName, argsRaw) {
					gate.invalidateWrite(toolName, argsRaw)
				}
				gate.record(toolName, string(argsRaw), feedText, err)
				_ = gate.save()
			}
			feedContent, _ := host.FeedResult(toolCtx, req.ConvId, toolName, argsRaw, feedText, err)
			feedContent = evidencePrefix + feedContent
			messages = append(messages, map[string]any{
				"role": "tool", "tool_call_id": tc.ID, "content": feedContent,
			})
			roundResults = append(roundResults, ev.Result)
		}

		// 本轮工具附带的图片:合并成一条 user vision 消息,紧跟在 tool 消息之后
		// (Chat Completions 的 tool 消息不能带图,只能降级到随后的 user 消息;
		// 视觉信息对模型而言完整,只是位置落在 user content 数组上)
		if len(roundImages) > 0 {
			// 上一条附图若还没降级(它那轮调用一直失败重试中),先降掉再追加:
			// 否则新消息会顶掉待降级下标,旧图就永久留在上下文里了。
			if pendingVisionIdx >= 0 && pendingVisionIdx < len(messages) {
				messages[pendingVisionIdx] = visionImagePlaceholder()
				lastPromptTokens, lastPromptMsgCount = 0, 0
				pendingVisionIdx = -1
				pendingImages = nil
			}
			messages = append(messages, mediaAttachMessage(roundImages))
			pendingVisionIdx = len(messages) - 1
			pendingImages = roundImages
		}

		// 循环检测:本轮工具调用与上一轮完全重复(参数+结果)才提示,由 loopGuard 判定
		if detail := guard.observe(resp.ToolCalls, roundResults); detail != "" {
			if !host.AskLoop(ctx, req, detail) {
				e.emitTerminal(host, req, StreamEvent{Kind: "error", ConvId: req.ConvId, RequestId: req.RequestId,
					Error: "检测到工具调用循环,已停止"})
				return
			}
			guard.reset() // 用户选择继续:重新积累,真死循环时再提醒一次
		}

		// 本轮耗时分段埋点:模型(含请求组装)/工具执行/等用户确认/合计。
		// 「一轮对话跑很久」时靠它定位是模型慢、命令长还是卡在权限确认上。
		ctxLogRoundEnd(req, round, llmMs, roundToolMs, roundAskMs,
			time.Since(roundStart).Milliseconds(), len(resp.ToolCalls), len(messages), EstimateMessagesTokens(messages))
	}
}
