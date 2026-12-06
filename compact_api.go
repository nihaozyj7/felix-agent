package main

import (
	"context"
	"errors"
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
	opt := compactRunOptions{
		ConvId:       convId,
		Messages:     &msgs,
		BaseURL:      cfg.APIServer,
		APIKey:       cfg.APIKey,
		CurrentModel: firstNonEmpty(req.Model, cfg.DefaultModel),
		ThresholdPct: cfg.CompressThreshold,
		Quality:      quality,
	}
	baseURL, apiKey := cfg.APIServer, cfg.APIKey
	opt.BaseURL, opt.APIKey = baseURL, apiKey

	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	summary, segs, err := a.runCompactAgent(ctx, opt)
	if err != nil {
		return ContextCompressResult{}, err
	}
	// 只统计覆盖量,不落盘改对话(前端持有权威历史)
	removed, covered := applyCompactSummary(&msgs, segs, summary)
	if removed == 0 {
		return ContextCompressResult{}, errors.New("没有可压缩的旧回合(历史太短,都已落在保留范围内)")
	}
	return ContextCompressResult{
		Summary:      summary,
		CoveredCount: covered,
		Removed:      removed,
		Model:        firstNonEmpty(resolveCompactionModel(cfg, opt.CurrentModel), cfg.DefaultModel),
		DurationMs:   time.Since(started).Milliseconds(),
	}, nil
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
