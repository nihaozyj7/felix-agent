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
 * 主路径先试 oneshot;原文塞不进模型窗口时返回 compactTooLarge,
 * 由调用方降级到子 agent(它把历史拆段落盘,靠多次读取绕过窗口限制)。
 */

// compactTooLarge 待压缩原文超出模型窗口,oneshot 不成立,应降级到子 agent。
var compactTooLarge = errors.New("待压缩原文超出单次摘要窗口")

// compactOneShotHeadroom 原文 + 输出预算相对模型窗口的占用上限。
// 取 0.8:留出 thinking/协议开销与输出空间,同时不会过早降级(窗口利用率低时
// 本来就该走 oneshot)。压缩阈值 % 是「主上下文触发压缩的线」,与这里的窗口
// 容量判定不是一回事,不要混用。
const compactOneShotHeadroom = 0.8

// runCompactOneShot 一次调用把待压缩原文压成自由 markdown 纪要。
// 成功返回 (摘要, segs, nil);原文过大返回 compactTooLarge;无内容返回
// compactNothingToDo;模型/解析失败返回错误(调用方据此降级到子 agent)。
func (a *App) runCompactOneShot(ctx context.Context, opt compactRunOptions) (string, []compactSegment, error) {
	if opt.Messages == nil || len(*opt.Messages) == 0 {
		return "", nil, compactNothingToDo
	}
	segs, _ := buildCompactSegments(*opt.Messages)
	if len(segs) == 0 {
		return "", nil, fmt.Errorf("%w(当前模型消息 %d 条,最近 %d 个回合会被保底保留)",
			compactNothingToDo, len(*opt.Messages), compactKeepTurns)
	}
	cfg := a.loadSettings()
	model := resolveCompactionModel(cfg, opt.CurrentModel)
	if model == "" {
		model = strings.TrimSpace(cfg.DefaultModel)
	}
	if model == "" {
		return "", nil, errors.New("没有可用的压缩模型")
	}

	var body strings.Builder
	for _, s := range segs {
		fmt.Fprintf(&body, "===== 段 %s =====\n%s\n\n", s.ID, s.body)
	}
	bodyText := body.String()
	inTokens := agent.EstimateMessagesTokens([]map[string]any{{"role": "user", "content": bodyText}})
	outBudget := int(float64(len([]rune(bodyText))) * chapterSizeGate)
	if outBudget < 500 {
		outBudget = 500
	}
	window := modelCtxLimit(cfg, model)
	if window > 0 && float64(inTokens+outBudget) > float64(window)*compactOneShotHeadroom {
		return "", nil, fmt.Errorf("%w:原文约 %d token + 摘要预算 %d token,模型窗口 %d",
			compactTooLarge, inTokens, outBudget, window)
	}

	system := promptText("compact_oneshot", map[string]any{
		"Conversation": bodyText,
		"MaxChars":     outBudget,
	})
	llm := &compactModelLLM{baseURL: opt.BaseURL, apiKey: opt.APIKey, model: model}
	if opt.OnProgress != nil {
		opt.OnProgress(compactProgress{
			Phase: "prepare",
			Text:  fmt.Sprintf("一次性摘要 %d 段原文(约 %d token,模型 %s)", len(segs), inTokens, model),
			Total: len(segs),
		})
		opt.OnProgress(compactProgress{Log: fmt.Sprintf("▸ 单次请求 · %d 段原文 ≈ %d tokens · 模型 %s",
			len(segs), inTokens, model)})
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	resp, err := llm.Chat(callCtx, system, nil, nil, outBudget)
	if err != nil {
		if opt.OnProgress != nil {
			opt.OnProgress(compactProgress{Log: "✗ 单次摘要失败:" + err.Error()})
		}
		return "", nil, err
	}
	summary := strings.TrimSpace(contentOf(resp.Message))
	if opt.OnProgress != nil {
		opt.OnProgress(compactProgress{Log: fmt.Sprintf("◂ 输出摘要 %d 字 · 用量 in %d / out %d tokens",
			len([]rune(summary)), resp.PromptTokens, resp.CompletionTokens)})
	}
	if summary == "" {
		return "", nil, errors.New("单次摘要返回空内容")
	}
	if n := len([]rune(summary)); n > outBudget {
		return "", nil, fmt.Errorf("单次摘要过长(%d 字符,上限 %d)", n, outBudget)
	}
	return summary, segs, nil
}

// contentOf 从 assistant 消息里取正文。
func contentOf(m map[string]any) string {
	s, _ := m["content"].(string)
	return s
}
