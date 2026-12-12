package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"felix/agent"
)

/* ================= 手动压缩(上下文面板的按钮) =================
 *
 * 与 loop 里的自动压缩共用同一条引擎,区别只有两点:
 *   - 输入是「当前实际上下文」(history 跳过已压缩部分后组装出来的完整序列),
 *     已经被压缩/裁剪掉的内容不会重新落盘;
 *   - 允许选档位:保留质量 / 极致压缩。
 *
 * 这里不做「逐条裁剪上下文」——旧画布形态(逐条勾选带不带)已经证明难用并整体移除,
 * 用户要的是「看一眼 + 一键压」。
 */

// ContextCompressRequest 手动压缩请求。
type ContextCompressRequest struct {
	ConvId           string          `json:"convId"`
	History          []agent.ChatMsg `json:"history"`
	CompactedSummary string          `json:"compactedSummary"`
	CompactedCount   int             `json:"compactedCount"`
	Model            string          `json:"model"`
	MaxContextTokens int             `json:"maxContextTokens"`
	// Quality 压缩档位:"quality"(保留质量,默认) | "max"(极致压缩)
	Quality string `json:"quality"`
}

// ContextCompressResult 手动压缩结果(前端据此更新 compacted 状态)。
type ContextCompressResult struct {
	Summary      string `json:"summary"`      // 渲染后的摘要正文
	CoveredCount int    `json:"coveredCount"` // 覆盖了多少条前端历史(累加用)
	Removed      int    `json:"removed"`      // 删掉了多少条模型消息
	Model        string `json:"model"`        // 实际使用的压缩模型
	DurationMs   int64  `json:"durationMs"`
}

// CompressContext 手动触发一次 agent 压缩,返回可直接写进对话 compacted 的摘要。
// 失败时返回错误(前端提示),不改动对话数据。
//
// 过程可见:压缩期间持续推 compact:progress(阶段/段进度/已用秒数),
// 可用 CancelCompact 中途取消 —— 面板关了也能在状态栏看到并停下它。
func (a *App) CompressContext(req ContextCompressRequest) (ContextCompressResult, error) {
	started := time.Now()
	convId := strings.TrimSpace(req.ConvId)
	if convId == "" {
		return ContextCompressResult{}, errors.New("缺少对话 id")
	}
	cfg := a.loadSettings()
	// 当前实际上下文:历史跳过已压缩部分,末尾无新 prompt(压缩的是已经发生过的内容)
	msgs := agent.BuildAgentMessages(req.History, req.CompactedSummary, req.CompactedCount, "")
	if len(msgs) == 0 {
		return ContextCompressResult{}, errors.New("当前对话没有可压缩的内容")
	}
	quality := req.Quality
	if quality != compactQualityMax {
		quality = compactQualityHigh
	}
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// 同一对话不允许并发压缩:两次运行会各自改写同一份历史,摘要互相覆盖
	if _, ok := a.beginCompactSession(convId, cancel); !ok {
		return ContextCompressResult{}, errors.New("该对话已有压缩在进行中,请等它完成或先取消")
	}
	a.progressCompactSession(convId, compactProgress{Phase: "prepare", Text: "正在切分待压缩的历史…"})
	// 过程日志的第一行:用户点下去之后要立刻看见「它开始了、用什么档位」
	qualityLabel := "保留质量"
	if quality == compactQualityMax {
		qualityLabel = "极致压缩"
	}
	a.progressCompactSession(convId, compactProgress{Log: "开始压缩 · 档位:" + qualityLabel})

	opt := compactRunOptions{
		ConvId:       convId,
		Messages:     &msgs,
		BaseURL:      cfg.APIServer,
		APIKey:       cfg.APIKey,
		CurrentModel: firstNonEmpty(req.Model, cfg.DefaultModel),
		ThresholdPct: cfg.CompressThreshold,
		Quality:      quality,
		OnProgress: func(p compactProgress) {
			a.progressCompactSession(convId, p)
		},
	}
	baseURL, apiKey := cfg.APIServer, cfg.APIKey
	opt.BaseURL, opt.APIKey = baseURL, apiKey

	summary, segs, mode, err := a.runCompactAgent(ctx, opt)
	if err != nil {
		if compactCanceledBy(ctx, err) {
			a.progressCompactSession(convId, compactProgress{Log: "✗ 已取消压缩"})
			a.endCompactSession(CompactProgressEvent{ConvId: convId, Canceled: true, Text: "已取消压缩"})
			return ContextCompressResult{}, errors.New("已取消压缩")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			/* 超时与用户取消是两件事:从前它被归到「已取消压缩」,用户明明没点停止,
			 * 界面却说他取消了 —— 而且真正的原因是上游慢,重试一次往往就好。 */
			msg := "压缩超时(上游响应太慢,超过时间上限);可以再点一次压缩重试"
			a.progressCompactSession(convId, compactProgress{Log: "✗ " + msg})
			a.endCompactSession(CompactProgressEvent{ConvId: convId, Error: msg, Text: msg})
			return ContextCompressResult{}, errors.New(msg)
		}
		a.progressCompactSession(convId, compactProgress{Log: "✗ 压缩失败:" + err.Error()})
		a.endCompactSession(CompactProgressEvent{ConvId: convId, Error: err.Error(), Text: err.Error()})
		return ContextCompressResult{}, err
	}
	// 只统计覆盖量,不落盘改对话(前端持有权威历史)
	removed, covered, applied := applyCompactSummary(ctx, &msgs, segs, summary)
	model := firstNonEmpty(resolveCompactionModel(cfg, opt.CurrentModel), cfg.DefaultModel)
	appendCompactRecord(convId, CompactRecord{
		Mode: mode, BeforeTokens: applied.BeforeTokens, AfterTokens: applied.AfterTokens,
		DurationMs: time.Since(started).Milliseconds(), KeptUserMsgs: applied.KeptUserMsgs,
		Segments: applied.Segments, SummaryRunes: applied.SummaryRunes,
		Model: model, Inflated: applied.Inflated,
	})
	if removed == 0 {
		msg := "没有可压缩的旧回合(历史太短,都已落在保留范围内)"
		if applied.Inflated {
			// 压缩后占用没降反升:回滚且明确告知,别让用户以为压缩坏了
			msg = "压缩后占用没有下降(摘要过长或原文本身较短),已保留原历史"
		}
		err := errors.New(msg)
		a.progressCompactSession(convId, compactProgress{Log: "✗ " + err.Error()})
		a.endCompactSession(CompactProgressEvent{ConvId: convId, Error: err.Error(), Text: err.Error()})
		return ContextCompressResult{}, err
	}
	a.progressCompactSession(convId, compactProgress{
		Log: fmt.Sprintf("✓ 完成:清理 %d 条旧消息,覆盖 %d 条历史,摘要 %d 字(占用 ≈ %d → %d token)",
			removed, covered, len([]rune(summary)), applied.BeforeTokens, applied.AfterTokens),
	})
	res := ContextCompressResult{
		Summary:      summary,
		CoveredCount: covered,
		Removed:      removed,
		Model:        model,
		DurationMs:   time.Since(started).Milliseconds(),
	}
	a.endCompactSession(CompactProgressEvent{
		ConvId: convId, Text: "压缩完成", Summary: summary,
		CoveredCount: covered, Removed: removed, Model: model,
	})
	return res, nil
}

// firstNonEmpty 返回第一个非空白字符串。
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
