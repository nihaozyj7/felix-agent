package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"felix/agent"
)

/* ================= 单次直接摘要(压缩主路径) =================
 *
 * 压缩子 agent 逐段读+写笔记+JSON 产物,实测两段对话要十几次调用 / 两分钟。
 * 对照实验(compactlab_test.go)显示:短历史一次调用直接出自由 markdown 纪要,
 * 事实命中率与子 agent 相同,耗时降到 ~5s、输入 token 降到 1/20。
 *
 * 主路径先试 oneshot;原文塞不进模型窗口时返回 errCompactTooLarge,
 * 由调用方降级到子 agent(它把历史拆段落盘,靠多次读取绕过窗口限制)。
 */

// errCompactTooLarge 待压缩原文超出模型窗口,oneshot 不成立,应降级到子 agent。
var errCompactTooLarge = errors.New("待压缩原文超出单次摘要窗口")

// compactOneShotHeadroom 原文相对模型窗口的占用上限。
// 取 0.8:留出输出空间与协议开销,同时不会过早降级(窗口利用率低时本来就该走 oneshot)。
// 只判定原文能否塞进窗口——摘要长度不设上限,压缩的详略完全由提示词决定。
// 压缩阈值 % 是「主上下文触发压缩的线」,与这里的窗口容量判定不是一回事,不要混用。
const compactOneShotHeadroom = 0.8

// compactOneShotTimeout 单次摘要的时间上限。超时只说明上游慢或上下文太大,
// **不是用户取消**(见 compactCanceledBy):调用方会继续降级到子 agent。
// 设为变量只是为了测试能把窗口压到毫秒级。
var compactOneShotTimeout = 2 * time.Minute

// runCompactOneShot 一次调用把待压缩原文压成自由 markdown 纪要。
// 成功返回 (摘要, segs, nil);原文过大返回 errCompactTooLarge;无内容返回
// errCompactNothingToDo;模型/解析失败返回错误(调用方据此降级到子 agent)。
func (a *App) runCompactOneShot(ctx context.Context, opt compactRunOptions) (string, []compactSegment, string, error) {
	if opt.Messages == nil || len(*opt.Messages) == 0 {
		return "", nil, "", errCompactNothingToDo
	}
	segs, _ := buildCompactSegments(*opt.Messages)
	if len(segs) == 0 {
		return "", nil, "", fmt.Errorf("%w(当前模型消息 %d 条,最近 %d 个回合会被保底保留)",
			errCompactNothingToDo, len(*opt.Messages), compactKeepTurns)
	}
	cfg := a.loadSettings()
	model := resolveCompactionModel(cfg, opt.CurrentModel)
	if model == "" {
		model = strings.TrimSpace(cfg.DefaultModel)
	}
	if model == "" {
		return "", nil, "", errors.New("没有可用的压缩模型")
	}

	// 确定性瘦身:工具结果压成一行指针、工具调用一行、长正文保首尾。
	// 它同时是摘要输入与「值不值得调模型」的判据 —— 先瘦身再判窗口,原文塞不进
	// 窗口但瘦身后塞得下时,就不必降级到压缩子 agent。
	digest := digestCompactSegments(*opt.Messages, segs)
	rawTokens := agent.EstimateMessagesTokens(*opt.Messages)
	inTokens := agent.EstimateMessagesTokens([]map[string]any{{"role": "user", "content": digest}})
	// 先判「瘦身后能否塞进窗口」:塞不下就只能降级到压缩子 agent(它拆段落盘、
	// 多次读取,绕过窗口限制)。这一步必须排在「值不值得调模型」之前 —— 小窗口模型
	// 上即使瘦身后很小,也可能仍然超窗。
	window := modelCtxLimit(cfg, model)
	if window > 0 && float64(inTokens) > float64(window)*compactOneShotHeadroom {
		return "", nil, "", fmt.Errorf("%w:瘦身后约 %d token,模型窗口 %d",
			errCompactTooLarge, inTokens, window)
	}
	if inTokens > 0 && inTokens <= compactDigestDirectMaxTokens {
		// 瘦身后已经足够小:再花一次模型调用把它改写成散文,省不下多少还必然丢细节
		if opt.OnProgress != nil {
			opt.OnProgress(compactProgress{
				Phase: "prepare",
				Text:  fmt.Sprintf("确定性瘦身后仅 ≈ %d token(原文 ≈ %d),跳过模型调用", inTokens, rawTokens),
				Total: len(segs),
			})
			opt.OnProgress(compactProgress{Log: fmt.Sprintf("▸ 确定性瘦身 · %d 段 · ≈ %d → %d tokens · 0 模型调用",
				len(segs), rawTokens, inTokens)})
		}
		return digest, segs, compactModeDigest, nil
	}

	system := promptText("compact_oneshot", map[string]any{
		"Conversation": digest,
	})
	llm := &compactModelLLM{baseURL: opt.BaseURL, apiKey: opt.APIKey, model: model, thinking: cfg.compactionThinking(model)}
	if opt.OnProgress != nil {
		opt.OnProgress(compactProgress{
			Phase: "prepare",
			Text:  fmt.Sprintf("一次性摘要 %d 段(原文 ≈ %d → 瘦身 ≈ %d token,模型 %s)", len(segs), rawTokens, inTokens, model),
			Total: len(segs),
		})
		opt.OnProgress(compactProgress{Log: fmt.Sprintf("▸ 单次请求 · %d 段 · ≈ %d → %d tokens · 模型 %s",
			len(segs), rawTokens, inTokens, model)})
	}
	callCtx, cancel := context.WithTimeout(ctx, compactOneShotTimeout)
	defer cancel()
	resp, err := llm.Chat(callCtx, system, nil, nil, 0)
	if err != nil {
		if opt.OnProgress != nil {
			opt.OnProgress(compactProgress{Log: "✗ 单次摘要失败:" + err.Error()})
		}
		return "", nil, "", err
	}
	summary := strings.TrimSpace(contentOf(resp.Message))
	if opt.OnProgress != nil {
		opt.OnProgress(compactProgress{Log: fmt.Sprintf("◂ 输出摘要 %d 字 · 用量 in %d / out %d tokens",
			len([]rune(summary)), resp.PromptTokens, resp.CompletionTokens)})
	}
	snapshot, tagged := parseStateSnapshot(summary)
	if opt.OnProgress != nil && !tagged {
		// 模型没按格式输出不算失败(纪要仍有内容),但要在过程日志里留痕,
		// 否则提示词失效会静默下去
		opt.OnProgress(compactProgress{Log: "· 未输出 <state_snapshot> 标签,按纯文本纪要处理"})
	}
	if snapshot == "" {
		return "", nil, "", errors.New("单次摘要返回空内容")
	}
	return snapshot, segs, compactModeOneShot, nil
}

/* ---------------- 结构化快照 ---------------- */

// 结构化快照标签(参考 gemini-cli 的 <state_snapshot>)。
//
// 让模型先在 scratchpad 里梳理、只把结论写进标签,宿主只取标签内的内容:
//   - 推理过程不进摘要块(不占上下文,也不会被接手方当成既有结论);
//   - 摘要结构稳定(固定小标题),后续压缩时能按字段合并而不是重写散文,
//     多次压缩的信息衰减因此明显变慢。
const (
	stateSnapshotOpen  = "<state_snapshot>"
	stateSnapshotClose = "</state_snapshot>"
)

// parseStateSnapshot 从模型输出里取出快照正文。
// 没写标签时把整段当正文返回(tagged=false):纪要依然有用,不因此判失败。
// 标签大小写不敏感(模型常写成 <STATE_SNAPSHOT>),开了标签没闭合时取到末尾。
func parseStateSnapshot(raw string) (body string, tagged bool) {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	i := strings.Index(lower, stateSnapshotOpen)
	if i < 0 {
		return s, false
	}
	rest := s[i+len(stateSnapshotOpen):]
	if j := strings.Index(strings.ToLower(rest), stateSnapshotClose); j >= 0 {
		return strings.TrimSpace(rest[:j]), true
	}
	return strings.TrimSpace(rest), true
}

// contentOf 从 assistant 消息里取正文。
func contentOf(m map[string]any) string {
	return messageContentText(m)
}
