package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"felix/agent"
	"felix/compact"
)

/* ================= 压缩编排:切段 → 落盘 → 子 agent → 校验 → 写回 =================
 *
 * loop 阈值压缩与手动压缩共用这一条路径,唯一区别是「输入从哪来」与「档位」。
 * 溢出路径(上游报超窗)不进这里:它对时间最敏感,继续走单次快速摘要。
 */

// 压缩档位(手动压缩可选;自动压缩固定用 quality)。
const (
	// compactQualityHigh 保留质量:优先保住细节与结论。
	compactQualityHigh = "quality"
	// compactQualityMax 极致压缩:只留仍然有用的结论与待办。
	compactQualityMax = "max"
)

// errCompactNothingToDo 没有可压缩的内容(历史太短 / 全在尾部活跃区)。
var errCompactNothingToDo = errors.New("没有可压缩的旧内容")

// compactProgress 压缩过程中的一次进度快照。
//
// Phase 与 compact.Event.Kind 同名(round/read/chapter),外加宿主自报的
// "prepare"(切段完成、子 agent 即将启动)。Done/Total 只对 read 有意义。
type compactProgress struct {
	Phase string
	Text  string
	Done  int
	Total int
	// Log 一条过程日志(非空时追加到界面下半部分那份滚动列表),与阶段/文案互斥。
	Log string
}

// compactRunOptions 一次 agent 压缩的参数。
type compactRunOptions struct {
	ConvId       string
	Messages     *[]map[string]any
	BaseURL      string
	APIKey       string
	CurrentModel string // 当前对话模型(用于挑压缩模型、比较窗口)
	ThresholdPct float64
	Quality      string
	// OnProgress 进度回调(宿主据此渲染压缩过程卡片/状态栏);可为 nil。
	OnProgress func(compactProgress)
}

// compactCanceledBy 判断压缩失败是否属于「用户取消」——是则立即收口、不再降级。
//
// 超时**不在其列**:2 分钟单次摘要超时只说明上游慢或上下文太大,应当继续降级;
// 从前把它一起当成取消,结果是本轮一次压缩都没发生(白等两分钟),下一轮原样重来,
// 而界面报「已取消压缩」,用户以为是自己点的。父上下文被取消(用户点停止、上层
// 关闭)才算真取消。
func compactCanceledBy(ctx context.Context, err error) bool {
	if errors.Is(err, context.Canceled) {
		return true
	}
	if ctx == nil {
		return false
	}
	return errors.Is(ctx.Err(), context.Canceled)
}

// runCompactAgent 执行一次压缩子 agent,返回渲染后的摘要与被压缩的段。
// 失败时 messages 不变(调用方据此降级到单次摘要)。
func (a *App) runCompactAgent(ctx context.Context, opt compactRunOptions) (string, []compactSegment, string, error) {
	if opt.Messages == nil || len(*opt.Messages) == 0 {
		return "", nil, "", errCompactNothingToDo
	}
	// 主路径:短历史一次调用直接出自由纪要(关思考)。原文塞不进窗口、或模型失败时
	// 才落到下面的子 agent(它拆段落盘、多次读取,绕过窗口限制)。取消不降级。
	if summary, segs, mode, err := a.runCompactOneShot(ctx, opt); err == nil {
		return withArchiveIndex(opt.ConvId, summary, segs), segs, mode, nil
	} else if compactCanceledBy(ctx, err) {
		// 用户点了停止(或上层已取消):立刻退出,不再去调模型 —— 那时再降级只会更慢
		return "", nil, "", err
	} else if errors.Is(err, context.DeadlineExceeded) {
		/* 单次摘要的 2 分钟超时不是用户取消:它只说明上游慢或上下文太大。
		 * 从前这里被当成「已取消」直接返回,结果是本轮一次压缩都没发生(白等两分钟),
		 * 下一轮原样重来,而界面上三处都报「已取消压缩」,用户以为是自己点的。 */
		if opt.OnProgress != nil {
			opt.OnProgress(compactProgress{Log: "单次摘要超时(2 分钟未返回),改用子 agent 分段压缩"})
		}
	} else if opt.OnProgress != nil {
		opt.OnProgress(compactProgress{Log: "单次摘要不可用(" + err.Error() + "),改用子 agent 分段压缩"})
	}
	cfg := a.loadSettings()
	segs, _ := buildCompactSegments(*opt.Messages)
	if len(segs) == 0 {
		// 带上条数:只有两三个回合、或都已经落在保底保留范围内时,这里会直接返回,
		// 用户看到「没有可压缩的旧内容」也能知道是历史不够长,而不是功能坏了。
		return "", nil, "", fmt.Errorf("%w(当前模型消息 %d 条,最近 %d 个回合会被保底保留)",
			errCompactNothingToDo, len(*opt.Messages), compactKeepTurns)
	}
	root, err := compactRootDir(opt.ConvId)
	if err != nil {
		return "", nil, "", err
	}
	archiveDir, err := writeCompactArchive(root, segs)
	if err != nil {
		return "", nil, "", err
	}
	sb, cleanup, err := newCompactSandbox(root)
	if err != nil {
		return "", nil, "", err
	}
	defer cleanup()

	cov := compact.NewCoverage()
	tools := compact.NewTools(sb, cov)
	model := resolveCompactionModel(cfg, opt.CurrentModel)
	if model == "" {
		// 请求没带模型名(手动压缩、或宿主上下文缺模型)时退回默认对话模型:
		// 压缩是「任务不能中断」的必需动作,不能因为拿不到模型名就放弃。
		model = strings.TrimSpace(cfg.DefaultModel)
	}
	if model == "" {
		return "", nil, "", fmt.Errorf("没有可用的压缩模型")
	}
	// 子 agent 的窗口:用它实际调用的模型窗口(已保证 ≥ 主模型,见 resolveCompactionModel)
	subCtxLimit := modelCtxLimit(cfg, model)

	quality := opt.Quality
	if quality != compactQualityMax {
		quality = compactQualityHigh
	}
	vars := map[string]any{
		"Segments":   renderSegmentList(segs),
		"Quality":    qualityDesc(quality),
		"SegmentNum": len(segs),
	}
	llm := &compactModelLLM{baseURL: opt.BaseURL, apiKey: opt.APIKey, model: model, thinking: cfg.compactionThinking(model)}

	// 子 agent 启动前先报一次总量:之后每轮/每段的进度才有分母可比对
	if opt.OnProgress != nil {
		opt.OnProgress(compactProgress{
			Phase: "prepare",
			Text:  fmt.Sprintf("已切分 %d 段,压缩子 agent 启动(模型 %s)", len(segs), model),
			Total: len(segs),
		})
	}

	res, err := compact.Run(ctx, compact.Config{
		LLM:      llm,
		Sandbox:  sb,
		Coverage: cov,
		Tools:    tools,
		System:   promptText("compact", vars),
		Task:     promptText("compact_task", vars),
		CtxLimit: subCtxLimit,
		// 与主 agent 同一个阈值百分比:用户设的 80% 对子 agent 同样成立
		ThresholdPct: opt.ThresholdPct,
		ReadFiles:    segmentRels(segs),
		Validate: func(raw string) error {
			/* 压缩素材没了(对话被删时 clearCompactDir 会抹掉 archive)时,任何校验
			 * 都不可能再通过:回查读不到原文、覆盖率也永远补不齐。这里先查一遍,
			 * 命中就返回 ErrAbort 让子 agent 立刻收口 —— 否则它会一轮轮催促模型读
			 * 「读不到的文件」,几千轮之后撞上上游窗口才结束。 */
			for _, s := range segs {
				if _, serr := os.Stat(filepath.Join(archiveDir, s.ID+".md")); serr != nil {
					return fmt.Errorf("%w:段 %s 的原文已不可读(压缩素材被清理)", compact.ErrAbort, s.ID)
				}
			}
			if err := validateCompactChapter(raw, segs, archiveDir); err != nil {
				return err
			}
			/* 读过才算数:没有这一道,模型第 1 轮直接写 out/chapter.json(列全段 ID、
			 * verbatim 随便抄一句)就能通过校验,原消息随即被替换成摘要 —— 而摘要其实
			 * 一个字节原文都没读过。压缩是唯一一条「静默改写历史」的路径,这种产物没有
			 * 任何观测信号(进度条照走、日志不报)。 */
			if missing := cov.Missing(segmentRels(segs)); len(missing) > 0 {
				return fmt.Errorf("还有 %d 段没有被读完(read 读到段尾才算):%s。请先把它们读完、把结论写进 notes/,再写产物",
					len(missing), strings.Join(missing, "、"))
			}
			return nil
		},
		// 停滞判定已按用户要求关闭(阈值无穷大):先让真实压缩过程完整跑给人看,
		// 再决定要不要保留这个检测器。刹车只剩「停止压缩」(ctx 取消)。
		StallRounds: -1,
		ModelName:   model,
		OnEvent: func(ev compact.Event) {
			if opt.OnProgress == nil {
				return
			}
			if ev.Kind == "log" {
				opt.OnProgress(compactProgress{Log: ev.Text})
				return
			}
			if ev.Kind == "done" {
				return
			}
			opt.OnProgress(compactProgress{Phase: ev.Kind, Text: ev.Text, Done: ev.Done, Total: ev.Total})
		},
	})
	if err != nil {
		return "", nil, "", err
	}
	summary, err := parseAndRenderChapter(res.Chapter)
	if err != nil {
		return "", nil, "", err
	}
	// 只保留仍被当前段引用的笔记(能复用才留,不能复用就清掉)
	pruneCompactNotes(root, segs)
	return withArchiveIndex(opt.ConvId, summary, segs), segs, compactModeSubAgent, nil
}

// applyCompactSummary 用摘要替换被压缩的段:保留其余消息,摘要块插到最前。
// 工具结果的缓存路径不能丢(压缩后仍要能按路径取回原文),附在摘要尾部;
// 被覆盖区间里的用户原话逐字保留(见 preserveUserVerbatim),同样附在摘要尾部。
func applyCompactSummary(ctx context.Context, messages *[]map[string]any, segs []compactSegment, summary string) (removed, coveredFront int, res compactApplyResult) {
	if messages == nil || len(*messages) == 0 || len(segs) == 0 {
		return 0, 0, res
	}
	orig := *messages
	before := agent.EstimateMessagesTokens(orig)
	res.BeforeTokens = before
	res.Segments = len(segs)
	drop := make(map[int]bool, len(segs)*4)
	for _, s := range segs {
		for i := s.From; i <= s.To && i < len(*messages); i++ {
			drop[i] = true
		}
	}
	kept := make([]map[string]any, 0, len(*messages))
	var removedMsgs []map[string]any
	for i, m := range *messages {
		if drop[i] {
			removedMsgs = append(removedMsgs, m)
			continue
		}
		kept = append(kept, m)
	}
	if len(removedMsgs) == 0 {
		return 0, 0, res
	}
	text := strings.TrimSpace(summary)
	if paths := collectToolCachePaths(removedMsgs); len(paths) > 0 {
		text += "\n\n[已清理的工具结果缓存]\n" + strings.Join(paths, "\n")
	}
	var verbatim string
	if verbatim, res.KeptUserMsgs = preserveUserVerbatim(text, removedMsgs, userPreserveBudget(ctx)); verbatim != "" {
		text += "\n\n" + verbatim
	}
	res.SummaryRunes = len([]rune(text))
	out := make([]map[string]any, 0, len(kept)+2)
	out = append(out, agent.SummaryBlock(text))
	// 保留部分若仍以旧摘要块开头(未被压缩的 prior-summary),跳过它避免出现两段摘要
	for _, m := range kept {
		if len(out) == 1 && isSummaryMessage(m) {
			continue
		}
		out = append(out, m)
	}
	next := agent.EnsureSummaryAck(agent.MergeAdjacentUsers(out))
	/* 自检(参考 gemini-cli 的 COMPRESSION_FAILED_INFLATED_TOKEN_COUNT):
	 * 压缩后估算没有变小,说明这次压缩没有收益 —— 摘要写得比原文还长,或原文本来就短。
	 * 此时回滚、历史保持原样:拿一个更大的上下文继续跑是最差的结局,而保留原样
	 * 至少信息不丢,用户还可以调阈值或换档位。 */
	if after := agent.EstimateMessagesTokens(next); after > before {
		*messages = orig
		res.AfterTokens = before
		res.Inflated = true
		return 0, 0, res
	} else {
		res.AfterTokens = after
	}
	*messages = next
	return len(removedMsgs), countFrontMessages(removedMsgs), res
}

// compactApplyResult 写回阶段的自检结果,供调用方记录与提示(见 compact_record.go)。
type compactApplyResult struct {
	BeforeTokens int  // 压缩前消息估算
	AfterTokens  int  // 压缩后消息估算(回滚时等于 BeforeTokens)
	Inflated     bool // 压缩后没有变小,已回滚
	KeptUserMsgs int  // 逐字保留的用户原话条数
	Segments     int  // 覆盖的段数
	SummaryRunes int  // 摘要正文(含保留原话与缓存路径)字符数
}

// compactUserKeepMaxTokens 压缩时逐字保留的用户原话总预算(参考 codex 的
// COMPACT_USER_MESSAGE_MAX_TOKENS = 20000)。
//
// 用户说过的硬性约束与偏好不会在之后重复出现,一旦被摘要改写或省略,接手方就会
// 按错的前提做事 —— 这是「压完就忘事」最直接的一个来源。摘要只保留结论,
// 而用户原话本身就是结论,所以不让模型改写它。
const compactUserKeepMaxTokens = 20000

// userPreserveBudget 用户原话的保留预算:不超过 compactUserKeepMaxTokens,
// 且不超过压缩目标预算的 1/4(小窗口上保留段不该吃掉大部分上下文)。
func userPreserveBudget(ctx context.Context) int {
	budget := compactUserKeepMaxTokens
	if t := agent.CompactThreshold(ctx); t > 0 {
		if q := t / 4; q < budget {
			budget = q
		}
	}
	if budget < 0 {
		budget = 0
	}
	return budget
}

// preserveUserVerbatim 从被移除的消息里挑出用户原话,逐字保留(按时间顺序)。
// 只认真正的用户输入:role=user 且不是摘要块(摘要块也是 user 角色)。
// 从最新往前挑到预算为止 —— 越近的原话越可能仍约束着当前任务。
// 返回保留文本与条数(条数进压缩记录,便于核对)。
//
// existing 是已经有摘要正文:确定性瘦身路径产出的 checkpoint 本就含用户原文,
// 已逐字包含的原话不再重复追加,否则摘要块会凭空膨胀一倍。
func preserveUserVerbatim(existing string, removedMsgs []map[string]any, budgetTokens int) (string, int) {
	if budgetTokens <= 0 || len(removedMsgs) == 0 {
		return "", 0
	}
	var picked []string
	used := 0
	for i := len(removedMsgs) - 1; i >= 0; i-- {
		m := removedMsgs[i]
		if role, _ := m["role"].(string); role != "user" {
			continue
		}
		if agent.IsSummaryBlock(m) {
			continue
		}
		body := strings.TrimSpace(contentOf(m))
		if body == "" {
			continue
		}
		if existing != "" && strings.Contains(existing, body) {
			continue // 已有正文里逐字包含了这条原话
		}
		cost := agent.EstimateMessagesTokens([]map[string]any{{"role": "user", "content": body}})
		if used+cost > budgetTokens {
			continue
		}
		used += cost
		picked = append(picked, body)
	}
	if len(picked) == 0 {
		return "", 0
	}
	// 挑的时候是倒序的,还原成时间顺序
	for i, j := 0, len(picked)-1; i < j; i, j = i+1, j-1 {
		picked[i], picked[j] = picked[j], picked[i]
	}
	return fmt.Sprintf("[被压缩区间的用户原话 · 逐字保留,共 %d 条]\n%s",
		len(picked), strings.Join(picked, "\n\n---\n\n")), len(picked)
}

// renderSegmentList 渲染给子 agent 看的段清单(纯数据,不是提示词正文)。
func renderSegmentList(segs []compactSegment) string {
	var b strings.Builder
	for i, s := range segs {
		kind := "用户回合"
		if s.Kind == "prior-summary" {
			kind = "旧摘要(需要吸收并改写,不要原样复制)"
		}
		fmt.Fprintf(&b, "%d. %s · %s · %d 行 · ID %s", i+1, s.Rel(), kind, s.Lines, s.ID)
		if s.Head != "" {
			fmt.Fprintf(&b, " · %s", s.Head)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// segmentRels 返回段在沙箱内的相对路径(覆盖校验用)。
func segmentRels(segs []compactSegment) []string {
	out := make([]string, 0, len(segs))
	for _, s := range segs {
		out = append(out, s.Rel())
	}
	return out
}

// qualityDesc 把档位译成提示词里的说明。
func qualityDesc(quality string) string {
	if quality == compactQualityMax {
		return "极致压缩——只保留之后仍然有用的结论与待办;过程、方法、试错细节全部丢弃"
	}
	return "保留质量——结论、待办、约束与关键路径都要留住;宁可长一些,也不要丢信息"
}
