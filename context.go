package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

/* ================= 上下文管理:工具结果价值分级 + 摘要压缩 =================
 *
 * 价值分级(回填给模型的 tool 消息):
 *   - 关键结果(命令失败):完整保留或落盘 + 尾部预览(错误信息通常在尾部);
 *   - 已摘要化结果(grep / list_dir):直接全文回填(固有上限已限体积,降级反而
 *     逼模型再去读文件);
 *   - 噪音结果(安装/构建类命令成功、或大量重复行):只回填一行状态,完整输出落盘;
 *   - 常规结果:≤ 阈值直接回填;超过阈值落盘 + 预览(read_file 头部、run_command 头尾)。
 * 预览的定位是「给模型足够线索判断要不要读全文」,不是代替读全文。
 *
 * 摘要压缩(窗口守卫,低频触发):上下文 token 估算超过
 * limit × compressThreshold/100 时,把最旧的「完整用户回合」压缩为摘要替换,
 * 保底保留最近 2 个回合;压缩失败降级为直接丢弃旧回合。注意:压缩会破坏缓存前缀
 * (摘要之后的内容下次请求全量 miss),所以只在逼近上限时触发,平时零开销。
 */

const (
	// toolCacheThreshold 结果超过该字符数时落盘缓存,回填只给预览
	toolCacheThreshold = 4000
	// defaultPreviewChars 默认回填预览上限(中文≈1 字 1 token,4K 足够判断是否读全文)
	defaultPreviewChars = 4000
	// noiseOutputChars 噪音判定下限:输出短于该值不判噪音(小输出直接回填)
	noiseOutputChars = 1000
	// runCmdPreviewHead / runCmdPreviewTail run_command 预览:结论在尾部,头 500 + 尾 2500
	runCmdPreviewHead = 500
	runCmdPreviewTail = 2500
	// defaultContextTokens Go 端兜底上下文上限(前端解析 auto 后传入,此处仅防未传)
	defaultContextTokens = 131072
	// maxOutputTokens 单次模型调用的输出上限(防单轮输出/工具参数爆炸;推理模型可覆盖)
	maxOutputTokens = 8192
	// weakLoopRepeatTimes 连续多少轮调用相同工具名列表判为疑似循环(参数可能变化,指纹检测逃逸的补充)
	weakLoopRepeatTimes = 8
	// compactKeepTurns 压缩时保底保留的最近回合数(最近一个完整回合 + 当前 prompt 回合)
	compactKeepTurns = 2
	// compactTargetRatio 压缩后 messages 的目标占比(limit × 60%)
	compactTargetRatio = 0.6
)

// noiseCommandRe 安装/构建类命令白名单:成功时输出几乎必然是无用噪音(进度/依赖树/横幅)。
// go 单独分支(仅 get/mod/install/build,不含 test——测试输出必须完整保留)。
var noiseCommandRe = regexp.MustCompile(`(?i)^\s*((npm|pnpm|yarn|bun|pip|pip3|pipenv|poetry|cargo|apt|apt-get|brew)\s+(install|add|update|upgrade|build|i|b)|go\s+(get|mod|install|build))\b`)

// isNoiseCommand 判断 run_command 的参数是否为安装/构建类命令(解析失败保守返回 false)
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

func tailPreview(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…(前文已省略)\n" + string(r[len(r)-n:])
}

func headTailPreview(s string, head, tail int) string {
	r := []rune(s)
	if len(r) <= head+tail {
		return s
	}
	return string(r[:head]) + "\n…(中段已省略)\n" + string(r[len(r)-tail:])
}

/* ---------------- 价值分级回填 ---------------- */

// feedResult 决定工具结果回填给模型的文本(价值分级 + 落盘 + 预览)。
// 返回回填文本与缓存文件路径(空表示未落盘)。
// 注意:此函数只影响「回填给模型」的内容;前端 tool_result 事件仍传完整结果。
func (a *App) feedResult(convId, toolName string, args json.RawMessage, result string, err error) (string, string) {
	if err != nil {
		// 关键结果:失败输出是调试线索,不裁成一行;超过阈值落盘 + 预览
		// (命令失败时错误类型在头部、输出细节在尾部 → 头尾预览,避免结论被截掉)
		if len([]rune(result)) <= toolCacheThreshold {
			return result, ""
		}
		return a.previewResult(convId, toolName, args, result, headTailPreview(result, 500, 3500))
	}
	// 已摘要化结果:直接全文回填(固有上限已限体积)
	if toolName == "grep" || toolName == "list_dir" {
		return result, ""
	}
	// 噪音判定:安装/构建类成功且输出足够大,或大量重复行 → 只回填状态行
	if (toolName == "run_command" && isNoiseCommand(args) && len([]rune(result)) > noiseOutputChars) || isRepeatLineNoise(result) {
		if path, werr := writeToolCache(convId, toolName, args, result); werr == nil {
			return fmt.Sprintf("(输出共 %d 行 / %d 字符,已省略。完整输出已保存: %s,确需查看可用 read_file 读取。)",
				countLines(result), len([]rune(result)), path), path
		}
	}
	// 常规结果
	if len([]rune(result)) <= toolCacheThreshold {
		return result, ""
	}
	var preview string
	if toolName == "run_command" {
		preview = headTailPreview(result, runCmdPreviewHead, runCmdPreviewTail)
	} else {
		preview = headPreview(result, defaultPreviewChars)
	}
	return a.previewResult(convId, toolName, args, result, preview)
}

// previewResult 把完整结果落盘并组装「已保存 + 预览」回填文本;落盘失败时退化为截断回填
func (a *App) previewResult(convId, toolName string, args json.RawMessage, result, preview string) (string, string) {
	path, err := writeToolCache(convId, toolName, args, result)
	if err != nil {
		return preview, ""
	}
	return fmt.Sprintf("[结果已保存] %s (共 %d 字符)\n[预览] %s\n需要更多内容请用 read_file 读取该路径(支持 offset 翻页)。",
		path, len([]rune(result)), preview), path
}

/* ---------------- 摘要压缩 ---------------- */

// estimateTextTokens 按字符加权估算文本 token:
// 非 ASCII(中文等,1 字≈1 token)每字计 1;ASCII(约 4 字符≈1 token)按 ÷4 截断。
// 本应用以中文对话为主,中文场景整体偏保守(估高),利于压缩阈值不误判;
// 纯 ASCII 短文本可能低估(如 3 字符算 0),但粗估只用于相对量级判断,可接受。
func estimateTextTokens(s string) int {
	cjk, ascii := 0, 0
	for _, r := range s {
		if r > 0x7f {
			cjk++
		} else {
			ascii++
		}
	}
	return cjk + ascii/4
}

// estimateMessagesTokens 粗估消息 token:文本按字符加权(见 estimateTextTokens),
// tool_calls 的参数 JSON 一并计入。
func estimateMessagesTokens(messages []map[string]any) int {
	total := 0
	for _, m := range messages {
		if c, ok := m["content"].(string); ok {
			total += estimateTextTokens(c)
		}
		if tcRaw, ok := m["tool_calls"]; ok {
			switch arr := tcRaw.(type) {
			case []llmToolCall:
				for _, tc := range arr {
					total += estimateTextTokens(tc.Function.Arguments)
				}
			case []any: // 防御:其他来源([]any 构建的 tool_calls)回退通用解析,避免静默低估
				for _, item := range arr {
					if mm, ok3 := item.(map[string]any); ok3 {
						if fn, ok4 := mm["function"].(map[string]any); ok4 {
							if args, ok5 := fn["arguments"].(string); ok5 {
								total += estimateTextTokens(args)
							}
						}
					}
				}
			}
		}
	}
	return total
}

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

// compactMessages 摘要压缩最旧的用户回合,直到剩余估算 ≤ limit × 60%。
// 保底保留最近 compactKeepTurns 个回合(最近完整回合 + 当前 prompt)。
// 摘要生成失败(无 titleModel / 调用失败)时降级为直接丢弃被压缩回合,保证对话继续。
// 返回被压缩的消息条数(0 = 未触发)与生成的摘要(空 = 未生成摘要)。
func (a *App) compactMessages(ctx context.Context, baseURL, apiKey string, cfg Settings, messages *[]map[string]any, ctxLimit int) (int, string) {
	if ctxLimit <= 0 {
		ctxLimit = defaultContextTokens
	}
	target := int(float64(ctxLimit) * compactTargetRatio)
	turns := splitMessageTurns(*messages)
	if len(turns) <= compactKeepTurns {
		return 0, ""
	}
	// 从最前累积可移除块,直到剩余估算 ≤ target
	remainTokens := estimateMessagesTokens(*messages)
	toRemove := 0
	for i := 0; i < len(turns)-compactKeepTurns; i++ {
		if remainTokens <= target {
			break
		}
		remainTokens -= estimateMessagesTokens(turns[i])
		toRemove = i + 1
	}
	if toRemove == 0 {
		return 0, ""
	}

	var removedMsgs []map[string]any
	for _, t := range turns[:toRemove] {
		removedMsgs = append(removedMsgs, t...)
	}
	summary := ""
	if titleModel := strings.TrimSpace(cfg.TitleModel); titleModel != "" {
		summary = a.buildCompactionSummary(ctx, baseURL, apiKey, titleModel, removedMsgs)
	}

	// 重组消息:剩余回合 + (可选)摘要头
	merged := make([]map[string]any, 0, len(*messages)-len(removedMsgs)+1)
	for _, t := range turns[toRemove:] {
		merged = append(merged, t...)
	}
	if strings.TrimSpace(summary) != "" {
		merged = append([]map[string]any{{
			"role":    "user",
			"content": "(上下文摘要,由旧对话压缩而来)\n" + summary,
		}}, merged...)
	}
	*messages = merged
	return len(removedMsgs), summary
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
			sb.WriteString(truncate(content, 800))
		case "assistant":
			if _, has := m["tool_calls"]; has {
				sb.WriteString("[模型调用工具]\n")
				continue
			}
			sb.WriteString("[助手] ")
			sb.WriteString(truncate(content, 800))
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
	prompt := "把以下对话压缩为简明摘要,保留:关键决策、文件路径、已执行/待办事项、用户偏好、已确认的事实。使用与对话相同的语言。只输出摘要正文。\n\n" +
		truncate(text, 30000)
	// 挂 ctx:用户停止生成时压缩请求一并取消
	reply, err := callLLMWithCtx(ctx, sharedLLMClient120(), baseURL, apiKey, model, prompt, nil)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(reply)
}

// isCompletionTokensModel 使用 max_completion_tokens 的模型(o1/o3/o4/gpt-5 等,
// 与 thinkingParamRules 一致;这些模型不认 max_tokens,注入会 400)
func isCompletionTokensModel(model string) bool {
	m := strings.ToLower(model)
	for _, k := range []string{"o1", "o3", "o4", "gpt-5"} {
		if strings.Contains(m, k) {
			return true
		}
	}
	return false
}
