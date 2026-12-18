package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"felix/agent"
)

/* ================= 压缩输入的确定性瘦身(0 模型调用) =================
 *
 * 直接摘要的输入原先是「段全文」:几千行工具结果整段塞进 prompt,输入 token
 * 高、单次调用慢,原文塞不进模型窗口时还得降级到压缩子 agent(两分钟级)。
 *
 * 参考 dsh-compaction-instant(VCC)与 OpenHands 的 observation masking:
 * 历史里真正占体积的是工具往返,而它们对「交接纪要」的贡献只是一句结论。
 * 于是先把待压缩区间做一遍确定性瘦身(不改写、不调模型):
 *   - 用户消息:保留原文(超长保首尾),它是事实来源;
 *   - 助手工具调用:每个调用压成一行,参数只留白名单里的关键键;
 *   - 工具结果:不进正文,只留首行线索 + 字符数 + 存档路径(段 ID);
 *   - 助手正文:超长保首尾。
 * 瘦身后足够小就直接当 checkpoint(跳过模型调用),否则用它当摘要输入。
 *
 * 已知简化:
 *   shortcut: 不做「连续同构样板行折叠」(snapcompact 的 shake),因为工具结果
 *   已整体压成一行,再折叠收益有限。若将来工具结果重新进入正文,必须补上。
 */

const (
	// digestUserMaxRunes 用户消息在瘦身文本里的保留长度(保首尾)。
	// 取 4000:足够容纳一条需求全文,又不让单条超长粘贴(日志/代码)复占体积。
	digestUserMaxRunes = 4000
	// digestTextMaxRunes 助手正文的保留长度。
	digestTextMaxRunes = 1200
	// digestToolHeadMaxRunes 工具结果首行线索的保留长度。
	digestToolHeadMaxRunes = 160
	// digestArgValueMaxRunes 工具调用参数值的保留长度。
	digestArgValueMaxRunes = 120
	// compactDigestDirectMaxTokens 瘦身文本小到可以「直接当 checkpoint」的阈值。
	// 取 6000:再花一次模型调用把 6k token 的结构化事实改写成几段散文,省不下
	// 多少还必然丢细节;超过这个量才值得付模型调用换可读的交接纪要。
	compactDigestDirectMaxTokens = 6000
)

// digestToolArgKeys 工具调用参数里值得保留的键(其余一律省略)。
// 这些键是「怎么复现这次调用」的唯一线索;write/edit 的整段正文则必须丢掉。
var digestToolArgKeys = []string{
	"path", "file_path", "pattern", "query", "command", "url", "skill",
	"action", "name", "filter", "include", "start_line", "end_line", "id", "topic",
}

// digestCompactSegments 把待压缩区间渲染成确定性瘦身文本。
// 输入是整段 messages 与段清单(段下标是相对整段 messages 的绝对值)。
func digestCompactSegments(msgs []map[string]any, segs []compactSegment) string {
	var b strings.Builder
	for _, s := range segs {
		fmt.Fprintf(&b, "===== 段 %s", s.ID)
		if s.Head != "" {
			fmt.Fprintf(&b, " · %s", s.Head)
		}
		b.WriteString(" =====\n")
		for i := s.From; i <= s.To && i < len(msgs); i++ {
			b.WriteString(digestMessage(msgs[i], s.ID))
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// digestMessage 把一条消息渲染成瘦身形式。
// messageContentText 取一条消息的文本内容:普通消息 content 是 string;
// 带图消息(agent.userMessageWithMedia)是 OpenAI vision 的 content 数组,
// 这里把其中的 text part 拼起来返回——压缩/摘要/原话保留都靠它,不能再裸做 .(string)。
func messageContentText(m map[string]any) string {
	switch c := m["content"].(type) {
	case string:
		return c
	case []map[string]any:
		parts := make([]string, 0, len(c))
		for _, p := range c {
			if t, _ := p["type"].(string); t != "text" {
				continue
			}
			if s, _ := p["text"].(string); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	case []any:
		parts := make([]string, 0, len(c))
		for _, raw := range c {
			p, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if t, _ := p["type"].(string); t != "text" {
				continue
			}
			if s, _ := p["text"].(string); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func digestMessage(m map[string]any, segID string) string {
	role, _ := m["role"].(string)
	content := messageContentText(m)
	switch role {
	case "user":
		if agent.IsSummaryBlock(m) {
			return "### 旧摘要(需要吸收并改写)\n" + truncMiddle(content, digestUserMaxRunes) + "\n\n"
		}
		return "### 用户\n" + truncMiddle(content, digestUserMaxRunes) + "\n\n"
	case "assistant":
		if tcs, ok := m["tool_calls"]; ok {
			text := strings.TrimSpace(content)
			var b strings.Builder
			if text != "" {
				b.WriteString("### 助手\n" + truncMiddle(text, digestTextMaxRunes) + "\n")
			}
			b.WriteString("### 助手 · 调用工具\n" + digestToolCalls(tcs) + "\n\n")
			return b.String()
		}
		return "### 助手\n" + truncMiddle(content, digestTextMaxRunes) + "\n\n"
	case "tool":
		head := firstLineOf(content)
		if head == "" {
			head = "(空)"
		}
		head = truncRunes(head, digestToolHeadMaxRunes)
		return fmt.Sprintf("### 工具结果(正文省略,原文见 archive/%s.md)\n%s · %d 字符\n\n",
			segID, head, len([]rune(content)))
	default:
		return fmt.Sprintf("### %s\n%s\n\n", role, truncMiddle(content, digestTextMaxRunes))
	}
}

// digestToolCalls 把一轮工具调用压成每行一条。
func digestToolCalls(v any) string {
	var b strings.Builder
	emit := func(name, args string) {
		b.WriteString("- " + name + "(" + digestArgs(args) + ")\n")
	}
	switch arr := v.(type) {
	case []agent.ToolCall:
		for _, tc := range arr {
			emit(tc.Function.Name, tc.Function.Arguments)
		}
	case []map[string]any:
		for _, tc := range arr {
			fn, _ := tc["function"].(map[string]any)
			name, _ := fn["name"].(string)
			args, _ := fn["arguments"].(string)
			emit(name, args)
		}
	case []any:
		for _, item := range arr {
			mm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			fn, _ := mm["function"].(map[string]any)
			name, _ := fn["name"].(string)
			args, _ := fn["arguments"].(string)
			emit(name, args)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// digestArgs 只保留白名单参数键;解析失败时退化为截断的原文。
func digestArgs(args string) string {
	args = strings.TrimSpace(args)
	if args == "" || args == "{}" {
		return "{}"
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(args), &m); err != nil {
		return truncRunes(strings.Join(strings.Fields(args), " "), digestArgValueMaxRunes)
	}
	parts := make([]string, 0, len(digestToolArgKeys))
	for _, k := range digestToolArgKeys {
		v, ok := m[k]
		if !ok {
			continue
		}
		s := strings.Join(strings.Fields(fmt.Sprint(v)), " ")
		if s == "" {
			continue
		}
		parts = append(parts, k+"="+truncRunes(s, digestArgValueMaxRunes))
	}
	if len(parts) == 0 {
		return "{…}"
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// firstLineOf 取正文第一行非空内容。
func firstLineOf(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

// truncRunes 按字符数截断(尾部补省略标记)。
func truncRunes(s string, max int) string {
	r := []rune(s)
	if max <= 0 || len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// truncMiddle 超长文本保首尾、舍中段,并标出省略量。
// 保首尾而不是只保头部:长正文的结论往往在末尾(总结、报错尾巴)。
func truncMiddle(s string, max int) string {
	r := []rune(s)
	if max <= 0 || len(r) <= max {
		return s
	}
	head := max * 3 / 4
	tail := max - head
	return fmt.Sprintf("%s\n…(省略 %d 字,原文见存档)…\n%s",
		string(r[:head]), len(r)-max, string(r[len(r)-tail:]))
}
