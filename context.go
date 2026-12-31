package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"felix/agent"
	"felix/ctxlog"
)

/* ================= 上下文管理:工具结果价值分级 + 摘要压缩 =================
 *
 * 价值分级(回填给模型的 tool 消息):
 *   - 关键结果(命令失败):完整保留或落盘 + 尾部预览(错误信息通常在尾部);
 *   - 已摘要化结果(grep / ls):直接全文回填(固有上限已限体积,降级反而
 *     逼模型再去读文件);
 *   - 抓取/搜索结果(web_fetch、内置 MCP 工具):一次性消费为主,阈值内全文
 *     回填,超过阈值落盘成结果文件 + 头部预览(要原文再按路径 read);
 *   - 噪音结果(安装/构建类命令成功、或大量重复行):只回填一行状态,完整输出落盘;
 *   - 常规结果:≤ 阈值直接回填;超过阈值落盘 + 预览(read 头部、命令工具 头尾)。
 * 预览的定位是「给模型足够线索判断要不要读全文」,不是代替读全文。
 *
 * 摘要压缩(窗口守卫,低频触发):当前实际输入(固定开销 + 消息估算)占完整上下文窗口
 * 的比例达到 compressThreshold% 时,把最旧的「完整用户回合」压缩为摘要替换,
 * 保底保留最近 2 个回合;压缩失败降级为直接丢弃旧回合。注意:压缩会破坏缓存前缀
 * (摘要之后的内容下次请求全量 miss),所以只在逼近上限时触发,平时零开销。
 */

const (
	// toolCacheThreshold 结果超过该字符数时落盘缓存,回填只给预览
	toolCacheThreshold = 4000
	// defaultPreviewChars 默认回填预览上限(中文≈1 字 1 token,4K 足够判断是否读全文)
	defaultPreviewChars = 4000
	// previewMinChars 上下文压力拉满(接近/超出压缩阈值)时的预览下限:
	// 再短就给不出判断线索了(约两屏代码),此时宁可让模型自己 read 翻页。
	previewMinChars = 800
	// toolCacheIndexMax 压缩时附在摘要后的「工具结果缓存路径」索引条数上限
	toolCacheIndexMax = 12
	// noiseOutputChars 噪音判定下限:输出短于该值不判噪音(小输出直接回填)
	noiseOutputChars = 1000
	// runCmdPreviewHead / runCmdPreviewTail命令工具预览:结论在尾部,头 500 + 尾 2500
	runCmdPreviewHead = 500
	runCmdPreviewTail = 2500
	// compactKeepTurns 压缩时保底保留的最近回合数(最近一个完整回合 + 当前 prompt 回合)
	compactKeepTurns = 2
	// compactIntraTurnKeepMsgs 单回合内免费裁剪的「尾部保留消息数」:更早的工具结果
	// 全部占位化,最近这段保留原文。取 30(≈15 轮 tool_calls + tool 往返数),
	// 与 agent/microcompact.go 的 microCompactKeepRounds 口径对齐(那边按轮数算「最近
	// K 轮不清理」);单回合长循环里真正需要的正是「最近这十几轮」的上下文。
	compactIntraTurnKeepMsgs = 30
	// compactTargetRatio 压缩后 messages 的目标占比(limit × 60%)
	compactTargetRatio = 0.6
	// summaryRollupChars 拼接式摘要块的长度上限:超过后整体重写合并成一段(低频)
	summaryRollupChars = 3000
	// compactionSummaryTimeout 摘要生成调用的独立超时。压缩发生在两轮模型调用之间,
	// 期间前端收不到任何流式事件;上游卡住时不能把整条任务挂死到 HTTP 客户端超时。
	// 取 45s:历史日志里 4 次压缩实测 30/38/65/31 秒(当时还没有 max_tokens 上限),
	// 超时砍到 20s 会把大部分压成「摘要失败 → 旧历史直接丢弃」,比多等几十秒更糟;
	// 45s 覆盖绝大多数样本,仍远小于原来的无上限挂死。配合压缩前的「正在压缩」提示,
	// 用户已能看到等待原因。
	compactionSummaryTimeout = 45 * time.Second
	// compactionSummaryMaxTokens 摘要输出上限:摘要只需要「要点 + 缓存路径」,
	// 不限制输出会让模型自由发挥,既慢又挤占后续上下文。取 3000:摘要调用本身的
	// token 成本相对一次压缩带来的全量 cache miss(实测 5 万级)可忽略,压得太狠
	// 反而丢掉关键结论。
	compactionSummaryMaxTokens = 3000
	// summaryPartHeadChars / summaryPartTailChars 摘要输入里普通消息(tool/assistant)
	// 的裁剪方式:头 + 尾。旧做法只留头部 800 字,而命令失败、编译报错都在尾部,
	// 摘要于是丢掉「踩过的坑」——恰好是最该跨压缩保留的信息。
	summaryPartHeadChars = 300
	summaryPartTailChars = 800
	// compactionInputHeadChars / compactionInputTailChars 摘要输入的「头 + 尾」保留字符数。
	// 被压缩的旧对话里,开头是任务目标与约定,结尾是最近进展/待办/失败结论,
	// 中段多为过程性输出;只留头部会丢掉「刚才做到哪、下一步要做什么」。
	compactionInputHeadChars = 12000
	compactionInputTailChars = 18000
)

// noiseCommandRe 安装/构建类命令白名单:成功时输出几乎必然是无用噪音(进度/依赖树/横幅)。
// go 单独分支(仅 get/mod/install/build,不含 test——测试输出必须完整保留)。
var noiseCommandRe = regexp.MustCompile(`(?i)^\s*((npm|pnpm|yarn|bun|pip|pip3|pipenv|poetry|cargo|apt|apt-get|brew)\s+(install|add|update|upgrade|build|i|b)|go\s+(get|mod|install|build))\b`)

// isNoiseCommand 判断命令工具的参数是否为安装/构建类命令(解析失败保守返回 false)
func isNoiseCommand(args json.RawMessage) bool {
	var p struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return false
	}
	return noiseCommandRe.MatchString(strings.TrimSpace(p.Command))
}

// isRepeatLineNoise 重复行检测:非空行 >200 且去重后 <30%,或连续相同行 ≥5 行 → 进度/刷屏类
func isRepeatLineNoise(s string) bool {
	raw := strings.Split(s, "\n")
	lines := make([]string, 0, len(raw))
	for _, l := range raw {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > 200 {
		seen := map[string]bool{}
		for _, l := range lines {
			seen[l] = true
		}
		if len(seen)*10 < len(lines)*3 { // 去重后 < 30%
			return true
		}
	}
	run := 1
	for i := 1; i < len(lines); i++ {
		if lines[i] == lines[i-1] {
			run++
			if run >= 5 {
				return true
			}
		} else {
			run = 1
		}
	}
	return false
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

/* ---------------- 预览截取(按 rune,避免切断多字节字符) ---------------- */

func headPreview(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "\n…(已截断,完整内容见上方路径)"
}

func headTailPreview(s string, head, tail int) string {
	r := []rune(s)
	if len(r) <= head+tail {
		return s
	}
	return string(r[:head]) + "\n…(中段已省略)\n" + string(r[len(r)-tail:])
}

// dynamicPreviewChars 按当前上下文压力缩放预览长度:
// 压力 0(宽松)→ defaultPreviewChars;压力 1(已达/超出消息预算)→ previewMinChars。
// 压力由 agent 引擎每轮写进工具执行上下文(agent.ContextPressureOf(ctx)),使回填量
// 与剩余预算挂钩,而不是恒定 4000 字符——长任务里工具结果正是上下文消耗的最大头。
// 用 ctx 而不是包级全局量:并发跑的对话/协同 agent 各用各的压力。
func dynamicPreviewChars(ctx context.Context) int {
	p := agent.ContextPressureOf(ctx)
	span := defaultPreviewChars - previewMinChars
	return defaultPreviewChars - int(float64(span)*p)
}

// dynamicHeadTail 按预览预算切「头 + 尾」:头部比例沿用 runCmdPreviewHead /
// runCmdPreviewTail 的 1:5(命令与报错的结论通常在尾部),总长随上下文压力缩放。
func dynamicHeadTail(ctx context.Context, s string) string {
	total := dynamicPreviewChars(ctx)
	ratio := float64(runCmdPreviewHead) / float64(runCmdPreviewHead+runCmdPreviewTail)
	head := int(float64(total) * ratio)
	if head < 100 {
		head = 100
	}
	tail := total - head
	return headTailPreview(s, head, tail)
}

/* ---------------- 价值分级回填 ---------------- */

// feedResult 决定工具结果回填给模型的文本(价值分级 + 落盘 + 预览)。
// 返回回填文本与缓存文件路径(空表示未落盘)。
// ctx 为本次工具执行的上下文:上下文压力从中读(agent.ContextPressureOf),
// 并发请求各自传自己的 ctx,互不干扰。
// 注意:此函数只影响「回填给模型」的内容;前端 tool_result 事件仍传完整结果。
func (a *App) feedResult(ctx context.Context, convId, toolName string, args json.RawMessage, result string, err error) (text, cachePath string) {
	started := time.Now()
	resultChars := utf8.RuneCountInString(result)
	defer func() {
		ctxLogToolResult(ctx, convId, toolName, resultChars, utf8.RuneCountInString(text), cachePath, err, started)
	}()
	if err != nil {
		// 关键结果:失败输出是调试线索,不裁成一行;超过阈值落盘 + 预览
		// (命令失败时错误类型在头部、输出细节在尾部 → 头尾预览,避免结论被截掉)
		if resultChars <= toolCacheThreshold {
			return result, ""
		}
		return a.previewResult(convId, toolName, args, result, dynamicHeadTail(ctx, result))
	}
	// 已摘要化结果:直接全文回填(固有上限已限体积)
	if toolName == "grep" || toolName == "ls" {
		return result, ""
	}
	// read 自己按 readMaxChars 分页(已含版本、行号及续读位置),不再套通用预览阈值。
	// 仅异常越界时保留落盘兜底。
	if toolName == "read" {
		if resultChars <= readMaxChars {
			return result, ""
		}
		return a.previewResult(convId, toolName, args, result, headPreview(result, dynamicPreviewChars(ctx)))
	}
	// web_fetch 已在工具内部把正文全文落盘、只返回执行回执(标题/状态/长度/保存路径),
	// 回执必须原样交给模型(保存路径不能被二次预览截断);这里不再缓存或截断它。
	if toolName == "web_fetch" {
		return result, ""
	}
	// 搜索类结果以「一次性消费」为主(读完要点就不必再留正文):超过阈值同样落盘 + 头部预览,
	// 模型需要原文时按路径 read 回来。
	if isBuiltinMCPTool(toolName) {
		if resultChars <= toolCacheThreshold {
			return result, ""
		}
		return a.previewResult(convId, toolName, args, result, headPreview(result, dynamicPreviewChars(ctx)))
	}
	// 噪音判定:安装/构建类成功且输出足够大,或大量重复行 → 只回填状态行
	if (isShellTool(toolName) && isNoiseCommand(args) && resultChars > noiseOutputChars) || isRepeatLineNoise(result) {
		if path, werr := writeToolCache(convId, toolName, args, result); werr == nil {
			return fmt.Sprintf("(输出共 %d 行 / %d 字符,已省略。完整输出已保存: %s,确需查看可用 read 读取。)",
				countLines(result), resultChars, path), path
		}
	}
	// 常规结果
	if resultChars <= toolCacheThreshold {
		return result, ""
	}
	var preview string
	if isShellTool(toolName) {
		preview = dynamicHeadTail(ctx, result)
	} else {
		preview = headPreview(result, dynamicPreviewChars(ctx))
	}
	return a.previewResult(convId, toolName, args, result, preview)
}

// previewResult 把完整结果落盘并组装「已保存 + 预览」回填文本;落盘失败时退化为截断回填
func (a *App) previewResult(convId, toolName string, args json.RawMessage, result, preview string) (string, string) {
	path, err := writeToolCache(convId, toolName, args, result)
	if err != nil {
		return preview, ""
	}
	return fmt.Sprintf(agent.ToolCachePathPrefix+"%s (共 %d 字符)\n[预览] %s\n需要更多内容请用 read 读取该路径(start_line/end_line 行号翻页)。",
		path, len([]rune(result)), preview), path
}

/* ---------------- 摘要压缩 ---------------- */

// splitMessageTurns 把消息序列切成「用户回合」块:每条 user 消息与其后的
// assistant/tool 消息组成一块(assistant 的 tool_calls 与对应 tool 结果天然成对)。
func splitMessageTurns(messages []map[string]any) [][]map[string]any {
	var turns [][]map[string]any
	var cur []map[string]any
	for _, m := range messages {
		role, _ := m["role"].(string)
		if role == "user" && len(cur) > 0 {
			turns = append(turns, cur)
			cur = nil
		}
		cur = append(cur, m)
	}
	if len(cur) > 0 {
		turns = append(turns, cur)
	}
	return turns
}

// isSummaryMessage 判断消息是否为压缩摘要占位。
// 摘要块统一由 agent.SummaryBlock 构造(user 角色 + 固定前缀),其后紧跟着
// 一条固定 assistant 确认。
func isSummaryMessage(m map[string]any) bool {
	return agent.IsSummaryBlock(m)
}

// countFrontMessages 统计消息块中「前端历史条数」:user + 纯文本 assistant
// (对应前端的一条 AI 消息)。原生 assistant-with-tool_calls 与 tool 消息
// 在前端历史中无对应条目,不计入——前端据此记录「已压缩进度」,
// 下次请求直接复用摘要,避免重复压缩。
// 摘要块的固定 assistant 确认消息同样不计入:它只发给模型看,界面上没有这条。
func countFrontMessages(msgs []map[string]any) int {
	n := 0
	for _, m := range msgs {
		// 摘要块与其固定确认在前端都没有对应条目(界面上只有摘要那段话本身不占一条消息),
		// 计入会让「已压缩进度」比实际多,下次请求就会多跳过几条真实历史。
		if agent.IsSummaryAck(m) || agent.IsSummaryBlock(m) {
			continue
		}
		role, _ := m["role"].(string)
		switch role {
		case "user":
			n++
		case "assistant":
			if _, has := m["tool_calls"]; !has {
				n++
			}
		}
	}
	return n
}

// dropToolRoundTrips 从回合中免费移除「assistant(tool_calls) + 紧随的 tool 结果」
// 往返组,保证消息序列合法(assistant.tool_calls 与其 tool 结果成对删除);
// 保留 user 与纯文本 assistant。对应 reasonix 的 snip/prune 免费裁剪层——
// 旧 tool 结果本就是「预览 + 路径」(价值分级产物),丢弃损失极小,且不调模型。
func dropToolRoundTrips(turn []map[string]any) (kept, dropped []map[string]any) {
	i := 0
	for i < len(turn) {
		role, _ := turn[i]["role"].(string)
		if role == "assistant" {
			if _, has := turn[i]["tool_calls"]; has {
				j := i + 1
				for j < len(turn) {
					if r, _ := turn[j]["role"].(string); r == "tool" {
						j++
						continue
					}
					break
				}
				dropped = append(dropped, turn[i:j]...)
				i = j
				continue
			}
		}
		kept = append(kept, turn[i])
		i++
	}
	return kept, dropped
}

// compactMessages 分层压缩最旧回合,直到剩余估算 ≤ limit × 60%:
//
//	① 免费裁剪旧工具往返组(不调模型;对应 reasonix snip/prune 层);
//	② 仍超预算才调用低成本模型把最旧完整回合压成摘要(付费);
//	③ 摘要生成失败时降级为直接丢弃被压缩回合,保证对话继续。
//
// 摘要块(以 summaryMsgPrefix 开头,连同其后那条固定 assistant 确认,两者同属首回合)
// 永不被压缩;保底保留最近 compactKeepTurns 个回合。
// 被移除的原始消息直接丢弃(归档功能已移除,不落盘),但生成的摘要块会写回
// messages 首部:同一次 Run 的后续轮次即可看到「旧历史里有什么」,不用等下次请求。
// 返回:removed 被移除的消息条数(0 = 未触发);
//
//	coveredFront 被覆盖的「前端历史条数」(user + 纯文本 assistant),前端据此
//	记录已压缩进度,下次请求直接复用摘要,避免重复压缩;
//	summary 生成的摘要(空 = 未生成/未触发)。
func (a *App) compactMessages(ctx context.Context, convId, baseURL, apiKey string, cfg Settings, messages *[]map[string]any, ctxLimit int) (removed, coveredFront int, summary string) {
	started := time.Now()
	beforeTok := agent.EstimateMessagesTokens(*messages)
	defer func() { ctxLogCompact(ctx, convId, beforeTok, removed, coveredFront, summary, started) }()
	if ctxLimit <= 0 {
		ctxLimit = agent.DefaultContextTokens
	}
	target := int(float64(ctxLimit) * compactTargetRatio)
	stopAt := compactStopAt(ctx, target)
	msgs := *messages

	turns := splitMessageTurns(msgs)
	// 摘要块(最早,由上次压缩生成)永不压缩:从其后开始找可压缩回合
	start := 0
	if len(turns) > 0 && isSummaryMessage(turns[0][0]) {
		start = 1
	}
	removable := turns[start:]
	// 旧摘要原文(若有):阶段② 的摘要在它基础上追加;纯免费裁剪时也必须原样保住,
	// 不能被本轮的「工具结果缓存路径索引」顶掉(见下方重组)。
	oldSummaryText := ""
	if start > 0 {
		oldSummaryText = summaryText(turns[0][0])
	}

	var removedMsgs []map[string]any
	// 阶段②被整块移除的回合:摘要输入只基于这些(已免费裁剪的 tool 往返不重复进摘要)
	var compactedBlocks []map[string]any
	/* 计数与容量:
	 * removedCount 是本次真正清理掉的消息条数;clonesInTurn[i] 是阶段①占位化后
	 * 仍留在回合 i 里的克隆条数(原消息已计入 removedCount,克隆不能再算一遍)。
	 * 从前阶段②把整回合(含克隆)原样追加进 removedMsgs,removedMsgs 会比 len(msgs)
	 * 还长,末尾重组的 make 容量算成负数直接 panic。 */
	removedCount := 0
	clonesInTurn := make([]int, len(removable))
	remain := agent.EstimateMessagesTokens(msgs)

	// 超窗自救的口径修正:上游已经报 400 超窗,说明我们的估算不可信(窗口填大了、
	// 网关/上游按自己的口径裁剪、图片按别的口径算……),此时不能再拿「估算还没到
	// 目标线」当作不压缩的理由。强制把目标压到当前估算的一半以下,保证这次一定
	// 腾出可观体积,而不是「压缩了一次但什么也没变」。
	if agent.CompactReason(ctx) == "overflow" {
		if half := remain / 2; half < target {
			target = half
			if target < 1 {
				target = 1
			}
			stopAt = target
		}
	}

	/* 阶段①:免费裁剪旧工具结果(就地占位化:保留 tool_calls 结构,只换正文,不调模型)。
	 *
	 * R14:这一段必须在「可整块压缩的回合数」早退之前。单回合长工具循环(agent 一口气
	 * 跑几十轮工具)里整个对话只有一个回合;若先按回合数早退,摘要压缩、免费裁剪、超窗
	 * 自救全部 removed=0,只能等上游 400 把本次推理作废。免费裁剪不依赖多回合,
	 * 单回合同样能占位化「最近若干轮之外」的旧工具结果。
	 */
	// ①a 旧回合(最近 compactKeepTurns 个回合之外的完整回合):整回合裁剪
	cropEnd := len(removable) - compactKeepTurns
	if cropEnd < 0 {
		cropEnd = 0
	}
	for i := 0; i < cropEnd; i++ {
		if remain <= target {
			break
		}
		if len(removable[i]) <= 1 {
			continue // 单条 user 回合无往返可裁
		}
		kept, saved, pruned := pruneToolResults(removable[i])
		if len(pruned) == 0 {
			continue
		}
		remain -= saved
		removedMsgs = append(removedMsgs, pruned...)
		removedCount += len(pruned)
		if len(kept) == len(removable[i]) {
			// 就地占位化(不是整组丢弃):原消息的克隆副本仍留在回合里
			clonesInTurn[i] += len(pruned)
		}
		removable[i] = kept
	}
	// ①b 最近回合(含单回合长循环的当前回合):每个回合保留最后
	// compactIntraTurnKeepMsgs 条消息(≈最近若干轮工具往返),只占位化更早的工具结果。
	// 这些旧结果本就是「预览 + 缓存路径」,占位化损失极小,却能把长循环从超窗边缘拉回。
	for i := 0; i < len(removable); i++ {
		if remain <= target {
			break
		}
		turn := removable[i]
		if len(turn) <= compactIntraTurnKeepMsgs+1 {
			continue
		}
		split := len(turn) - compactIntraTurnKeepMsgs
		prefix := turn[:split]
		kept, saved, pruned := pruneToolResults(prefix)
		if len(pruned) == 0 {
			continue
		}
		// 前缀裁剪结果 + 原样保留的尾部(新建切片,避免复用底层数组串数据)
		nextTurn := make([]map[string]any, 0, len(turn))
		nextTurn = append(nextTurn, kept...)
		nextTurn = append(nextTurn, turn[split:]...)
		remain -= saved
		removedMsgs = append(removedMsgs, pruned...)
		removedCount += len(pruned)
		if len(kept) == len(prefix) {
			clonesInTurn[i] += len(pruned)
		}
		removable[i] = nextTurn
	}

	// 免费裁剪后连「整块移除」都没得做:没有任何可压缩内容
	if len(removable) <= compactKeepTurns && removedCount == 0 {
		return 0, 0, ""
	}

	// 阶段②:仍超预算 → 最旧完整回合摘要化(或降级丢弃)
	toRemove := 0
	for i := 0; i < len(removable)-compactKeepTurns; i++ {
		if remain <= stopAt {
			break
		}
		remain -= agent.EstimateMessagesTokens(removable[i])
		// 该回合里已被阶段①占位化并计过数的克隆不再重复计数
		removedCount += len(removable[i]) - clonesInTurn[i]
		removedMsgs = append(removedMsgs, removable[i]...)
		compactedBlocks = append(compactedBlocks, removable[i]...)
		toRemove = i + 1
	}
	if toRemove == 0 && removedCount == 0 {
		return 0, 0, ""
	}
	// 摘要模型:优先当前对话模型(能力与风格和本轮一致,且一定可用);拿不到当前模型
	// 时才回退设置里的标题模型。压缩是「任务不能中断」的必需动作,不能因为没配标题
	// 模型就退化成「静默丢弃旧历史」——那是压缩质量最差的一种降级。
	summaryModel := resolveCompactionModel(cfg, agent.Model(ctx))

	// 摘要块拼接式更新:旧摘要原文保留,本次移除的回合单独摘要后追加到尾部
	// (见 compaction_merge.go)。旧摘要字节不变,缓存前缀才不会被整体打穿。
	// 仅当本次整块移除了完整回合时才调模型;纯免费裁剪阶段不生成摘要。
	if len(compactedBlocks) > 0 {
		if summaryModel != "" {
			// 摘要要同步调一次模型(数秒到十几秒),这段时间前端收不到任何流式事件,
			// 看起来像卡死;先推一条轻提示。复用前端已处理的 context_compacted 事件,
			// 但不带 CoveredCount —— 该字段会触发前端回写已压缩进度,这里只是提示。
			if h := agent.HostFrom(ctx); h != nil {
				h.Emit(StreamEvent{Kind: "context_compacted", ConvId: convId, RequestId: agent.RequestId(ctx),
					Content: "正在压缩上下文(旧对话交给模型生成摘要,期间无输出是正常的)…"})
			}
			summary = a.mergeCompactionSummary(ctx, baseURL, apiKey, summaryModel, oldSummaryText, compactedBlocks)
		} else {
			// 没有任何可用模型(标题模型为空且当前模型未知):明确记录原因,
			// 而不是让「摘要为空」看起来像一次无来由的失败。
			ctxlog.Emit(convId, "compact_summary", map[string]any{
				"model": "", "ok": false, "truncated": false,
				"hint": "未配置摘要模型且当前对话模型未知,旧历史只能直接丢弃",
			})
		}
	}

	// 被移除的原始消息直接丢弃(归档功能已移除,不落盘)
	coveredFront = countFrontMessages(removedMsgs)

	// 但「工具结果的缓存路径」不能丢:被丢弃的 tool 消息正文里就写着完整输出的落盘路径
	// (见 previewResult 的 [结果已保存] 前缀),丢了线索模型只能重跑命令。
	// 把它们做成索引挂在摘要尾部,压缩后仍能按路径 read 取回原始输出。
	// 摘要生成失败时也保留索引——此时它就是唯一还带着「旧内容在哪」的锚点。
	if paths := collectToolCachePaths(removedMsgs); len(paths) > 0 {
		head := strings.TrimSpace(summary)
		if head == "" {
			// 区分「摘要模型失败」与「只做了免费裁剪」:后者没有摘要失败,不能误导用户
			if len(compactedBlocks) > 0 {
				head = "(旧对话摘要生成失败,以下为被清理的工具结果缓存,需要细节请按路径 read)"
			} else {
				head = "(已清理旧工具结果,以下为完整输出的缓存路径,需要细节请按路径 read)"
			}
		}
		summary = head + "\n\n[已清理的工具结果缓存]\n" + strings.Join(paths, "\n")
	}

	/* 纯免费裁剪(R14 阶段①)不会调用摘要模型,此时 summary 里只有本轮新收集的
	 * [已清理的工具结果缓存] 索引。若已有旧摘要块,重组时必须把索引接在旧摘要尾部
	 * 一起回写:否则重组分支「summary 非空 → 跳过 turns[:start]」会把旧摘要整段丢掉,
	 * 本次 Run 的后续轮次就看不到早期历史(前端要等下一次请求才把摘要补回来)。
	 * 有阶段②整块移除时 summary 已是「旧摘要 + 新追加段」,不需要再拼。 */
	if len(compactedBlocks) == 0 && oldSummaryText != "" {
		if idx := strings.TrimSpace(summary); idx != "" {
			summary = strings.TrimSpace(oldSummaryText + "\n\n" + idx)
		}
	}

	// 重组:摘要块 + 固定 assistant 确认 + 保留回合(含阶段①裁剪结果)。
	// R16:新摘要必须写回 messages —— 只删不摘时,同一次 Run 的后续轮次完全不知道
	// 被删掉的旧历史里有什么(前端要等下一次请求才把摘要带回来)。写入位置与
	// BuildAgentMessages 一致:序列最前面的摘要块(+ 其后那条固定 assistant 确认);
	// 旧摘要块已被合并进 summary(拼接或整体重写),故跳过 turns[:start] 里的旧块,
	// 避免出现两段摘要。
	// 容量按原序列上界取:去掉/占位化只会变少,新加的只有摘要块与确认最多 2 条。
	merged := make([]map[string]any, 0, len(msgs)+2)
	if s := strings.TrimSpace(summary); s != "" {
		// 固定 assistant 确认由 EnsureSummaryAck 统一决定(保留回合首条是
		// assistant 时不能插,否则连续 assistant)。
		merged = append(merged, agent.SummaryBlock(s))
	} else if start > 0 {
		// 摘要生成失败:保留旧摘要块原样,信息不丢(与拼接式更新的失败保底一致)
		merged = append(merged, turns[0]...)
	}
	for i, t := range removable {
		if i < toRemove {
			continue
		}
		merged = append(merged, t...)
	}
	*messages = agent.EnsureSummaryAck(agent.MergeAdjacentUsers(merged))
	return removedCount, coveredFront, summary
}

// collectToolCachePaths 从被移除的消息里提取工具结果的缓存路径(去重、限量)。
// 这些路径指向完整输出,是压缩后「按需取回细节」的唯一线索。
// 索引本身也占上下文,故最多保留 toolCacheIndexMax 条。
func collectToolCachePaths(msgs []map[string]any) []string {
	seen := make(map[string]bool, len(msgs))
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		content, _ := m["content"].(string)
		if !strings.Contains(content, agent.ToolCachePathPrefix) {
			continue
		}
		for _, line := range strings.Split(content, "\n") {
			path, ok := agent.CachePathFromLine(line)
			if !ok || seen[path] {
				continue
			}
			seen[path] = true
			out = append(out, "- "+path)
			if len(out) >= toolCacheIndexMax {
				return out
			}
		}
	}
	return out
}

// modelCtxLimit 按模型解析上下文窗口(全项目统一口径):设置里的「按模型输入上限」
// 优先,其次内置窗口表,最后 DefaultContextTokens。
// 必须有这一个函数:引擎按内置表算压缩阈值、宿主按设置覆盖算预算,两处若各用一套
// 口径,「压缩模型窗口 ≥ 主模型窗口」这个比较结论就不可信。
func modelCtxLimit(cfg Settings, model string) int {
	if v := modelCtxInput(cfg, model); v > 0 {
		return v
	}
	return agent.ResolveContextLimit(model)
}

// modelCtxInput 模型中「按模型设置的输入上限」(只读设置,不落内置表兜底,未设置或 <1024 返回 0)。
// 全项目所有读 ModelContexts[model].Input 的地方(ContextOverrides / ACP 预算与下拉)都走这里,
// 1024 门槛只有这一处。
func modelCtxInput(cfg Settings, model string) int {
	if mc, ok := cfg.ModelContexts[model]; ok && mc.Input >= 1024 {
		return mc.Input
	}
	return 0
}

// resolveCompactionModel 选择上下文压缩用的模型,按优先级:
//
//  1. 设置里的压缩专用模型(建议低价快模型)——但仅当其上下文窗口 ≥ 当前对话模型;
//     压缩要把被压缩的整段内容读进来,窗口更小的模型只会更慢、更依赖分段读取;
//  2. 当前对话模型(能力与风格和本轮一致,且一定可用);
//  3. 设置里的标题模型(空串 = 无可用模型)。
//
// 后两级是必需的保底:压缩是「任务不能中断」的必需动作,不能因为没配压缩模型就
// 退化成「静默丢弃旧历史」——那是压缩质量最差的一种降级。
func resolveCompactionModel(cfg Settings, currentModel string) string {
	cur := strings.TrimSpace(currentModel)
	if m := strings.TrimSpace(cfg.CompactModel); m != "" {
		// 拿不到当前模型时(如手动压缩没带模型名)无从比较,直接用配置值
		if cur == "" || modelCtxLimit(cfg, m) >= modelCtxLimit(cfg, cur) {
			return m
		}
	}
	if cur != "" {
		return cur
	}
	return strings.TrimSpace(cfg.TitleModel)
}

// clipSummaryContent 摘要输入里普通消息的裁剪:保留头 + 尾。头部是命令与调用意图,
// 尾部是结论/报错,中段过程性输出用一行标记替代。
func clipSummaryContent(s string, head, tail int) string {
	r := []rune(s)
	if len(r) <= head+tail {
		return s
	}
	return string(r[:head]) + fmt.Sprintf("…(省略 %d 字符)…", len(r)-head-tail) + string(r[len(r)-tail:])
}

// summaryInputDigest 摘要输入的头尾保留:总长超过「头 + 尾」预算时,保留开头
// (任务目标/约定)与结尾(最近进展/待办/失败结论),中段用一行标记替代。
// 只留头部的旧做法会把「刚才做到哪、下一步做什么」整段丢掉,摘要随之失真。
// 返回摘要输入文本与保留的字符数(供埋点记录 input/kept)。
func summaryInputDigest(text string) (string, int) {
	r := []rune(text)
	keep := compactionInputHeadChars + compactionInputTailChars
	if len(r) <= keep {
		return text, len(r)
	}
	omitted := len(r) - keep
	head := string(r[:compactionInputHeadChars])
	tail := string(r[len(r)-compactionInputTailChars:])
	return head + fmt.Sprintf("\n…(中段已省略 %d 字符;结论与待办通常在结尾,尾部已保留)…\n", omitted) + tail, keep
}

// buildCompactionSummary 调低成本模型把被压缩的对话块压成摘要;失败返回空串
func (a *App) buildCompactionSummary(ctx context.Context, baseURL, apiKey, model string, msgs []map[string]any) string {
	var sb strings.Builder
	for _, m := range msgs {
		role, _ := m["role"].(string)
		content, _ := m["content"].(string)
		switch role {
		case "tool":
			sb.WriteString("[工具结果] ")
			sb.WriteString(clipSummaryContent(content, summaryPartHeadChars, summaryPartTailChars))
		case "assistant":
			if _, has := m["tool_calls"]; has {
				sb.WriteString("[模型调用工具]\n")
				continue
			}
			sb.WriteString("[助手] ")
			sb.WriteString(clipSummaryContent(content, summaryPartHeadChars, summaryPartTailChars))
		default:
			sb.WriteString("[用户] ")
			sb.WriteString(content)
		}
		sb.WriteString("\n")
	}
	text := strings.TrimSpace(sb.String())
	if text == "" {
		return ""
	}
	digest, kept := summaryInputDigest(text)
	// 记录摘要输入体积与保留量:压缩质量差时(摘要漏掉结尾待办)能据此判断
	// 是不是输入被截得太狠。埋点关闭时为空操作。
	ctxlog.Emit(agent.ConvId(ctx), "compact_summary", map[string]any{
		"model":      model,
		"ok":         true,
		"inputChars": len([]rune(text)),
		"keptChars":  kept,
		"truncated":  kept < len([]rune(text)),
	})
	prompt := promptText("compaction", map[string]any{"Conversation": digest})
	// 挂 ctx:用户停止生成时压缩请求一并取消;再加独立短超时,避免上游卡住时
	// 压缩阶段(前端零事件)挂死整条任务。限定输出长度让摘要更快返回。
	sctx, cancel := context.WithTimeout(ctx, compactionSummaryTimeout)
	defer cancel()
	reply, err := callLLMWithParams(sctx, sharedLLMClient120(), baseURL, apiKey, model, prompt, nil,
		map[string]any{"max_tokens": compactionSummaryMaxTokens})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(reply)
}
