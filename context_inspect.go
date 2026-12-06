package main

import (
	"errors"
	"strconv"
	"strings"

	"felix/agent"
)

/* ================= 上下文查看(上下文面板) =================
 *
 * 面板要回答的是「这一轮到底发了什么、各自吃了多少」:
 *   - 固定开销:system prompt(每轮无条件注入)+ 工具 schema(每轮随请求携带);
 *   - 摘要块:早期对话被压缩后的替换物;
 *   - 逐条消息:按真实发送顺序列出,带各自的估算 token 与预览。
 *
 * 组装一律走 agent.BuildAgentMessages(与真实发送同一条链路),否则面板显示的东西
 * 和模型收到的东西会不一致 —— 那种「看着还能压,一压就报超窗」的分歧最难查。
 *
 * 只读接口:工作区走 workspaceIfRegistered(读路径不懒创建,见 AGENTS.md 的约定)。
 */

// ContextInspectItem 上下文里的一项(固定开销的一段,或一条消息)。
type ContextInspectItem struct {
	Kind    string `json:"kind"`    // "system" | "tools" | "summary" | "user" | "assistant" | "tool"
	Label   string `json:"label"`   // 展示名(「工具 schema ×32」「工具结果 read」…)
	Tokens  int    `json:"tokens"`  // 估算 token
	Chars   int    `json:"chars"`   // 字符数(schema 项为 0)
	Preview string `json:"preview"` // 单行预览(text 消息才有)
}

// ContextInspectResult 上下文占用概况 + 构成清单。
type ContextInspectResult struct {
	Model         string               `json:"model"`
	Limit         int                  `json:"limit"`         // 上下文窗口
	ThresholdPct  float64              `json:"thresholdPct"`  // 压缩阈值(%)
	TriggerTokens int                  `json:"triggerTokens"` // 触发线 = Limit × 阈值%
	FixedTokens   int                  `json:"fixedTokens"`   // system + 工具 schema
	SystemTokens  int                  `json:"systemTokens"`
	SchemaTokens  int                  `json:"schemaTokens"`
	MessageTokens int                  `json:"messageTokens"`
	TotalTokens   int                  `json:"totalTokens"`
	MessageCount  int                  `json:"messageCount"`
	Compactable   int                  `json:"compactable"` // 本次可被压缩的条数
	Retained      int                  `json:"retained"`    // 保底保留(活跃区)条数
	Items         []ContextInspectItem `json:"items"`
	Empty         bool                 `json:"empty"` // 没有可发送的内容(新对话)
}

// inspectPreviewChars 单条消息预览的字符上限:清单是用来「看清在吃什么」的,
// 不是读全文的入口(工具结果的全文在 toolcache / 工作区里)。
const inspectPreviewChars = 160

// InspectContext 返回当前上下文的占用概况与构成清单。
// 载荷与手动压缩同一个结构:前端把将要发送的历史、摘要块与覆盖条数一起带过来。
func (a *App) InspectContext(req ContextCompressRequest) (ContextInspectResult, error) {
	convId := strings.TrimSpace(req.ConvId)
	if convId == "" {
		return ContextInspectResult{}, errors.New("缺少对话 id")
	}
	cfg := a.loadSettings()
	model := firstNonEmpty(req.Model, cfg.DefaultModel)
	limit := req.MaxContextTokens
	if limit <= 0 {
		limit = modelCtxLimit(cfg, model)
	}
	ws, _ := workspaceIfRegistered(convId)

	// 固定开销:system prompt(与引擎同一个构建入口)+ 工具 schema(与引擎同一过滤口径)
	system := agent.BuildAgentSystem(cfg.agentConfig(), ws, a)
	schemas := a.ToolSchemas(disabledToolSet(cfg), model)
	systemTokens := agent.EstimateMessagesTokens([]map[string]any{{"role": "system", "content": system}})
	schemaTokens := agent.EstimateToolSchemasTokens(schemas)

	msgs := agent.BuildAgentMessages(req.History, req.CompactedSummary, req.CompactedCount, "")
	// 空 prompt 会让组装函数补一条「继续」兜底消息(续跑语义)。面板看的是
	// 「下一轮真正会发的内容」,那条补位只是为了构造合法请求,不属于上下文构成。
	if n := len(msgs); n > 0 {
		if c, _ := msgs[n-1]["content"].(string); c == agent.ContinuePrompt {
			msgs = msgs[:n-1]
		}
	}
	res := ContextInspectResult{
		Model:        model,
		Limit:        limit,
		ThresholdPct: cfg.CompressThreshold,
		FixedTokens:  systemTokens + schemaTokens,
		SystemTokens: systemTokens,
		SchemaTokens: schemaTokens,
		MessageCount: len(msgs),
		Empty:        len(msgs) == 0,
		Items:        make([]ContextInspectItem, 0, len(msgs)+2),
	}
	if res.ThresholdPct > 0 && res.ThresholdPct <= 100 {
		res.TriggerTokens = int(float64(limit) * res.ThresholdPct / 100)
	}

	if system != "" {
		res.Items = append(res.Items, ContextInspectItem{
			Kind: "system", Label: "system prompt", Tokens: systemTokens, Chars: runeLen(system),
			Preview: previewLine(firstMeaningfulText(system), inspectPreviewChars),
		})
	}
	if len(schemas) > 0 {
		res.Items = append(res.Items,
			ContextInspectItem{Kind: "tools", Label: "工具 schema ×" + strconv.Itoa(len(schemas)), Tokens: schemaTokens})
	}

	// 逐条消息:tool 结果按 callId 找回工具名(「工具结果 read」比「工具结果」有用得多)
	toolNames := make(map[string]string)
	for _, m := range msgs {
		role, _ := m["role"].(string)
		content, _ := m["content"].(string)
		item := ContextInspectItem{Kind: role, Chars: runeLen(content)}
		switch role {
		case "system":
			item.Label = "system prompt"
		case "user":
			item.Label = "用户"
		case "assistant":
			if names := toolCallNames(m["tool_calls"]); len(names) > 0 {
				item.Label = "助手 · 调用 " + strings.Join(names, ", ")
				for i, id := range toolCallIDs(m["tool_calls"]) {
					if i < len(names) {
						toolNames[id] = names[i]
					}
				}
			} else {
				item.Label = "助手"
			}
		case "tool":
			id, _ := m["tool_call_id"].(string)
			if n := toolNames[id]; n != "" {
				item.Label = "工具结果 " + n
			} else {
				item.Label = "工具结果"
			}
		default:
			item.Label = role
		}
		if isSummaryMessage(m) {
			item.Kind = "summary"
			item.Label = "已压缩摘要"
		}
		item.Tokens = agent.EstimateMessagesTokens([]map[string]any{m})
		item.Preview = previewLine(content, inspectPreviewChars)
		res.Items = append(res.Items, item)
	}
	res.MessageTokens = agent.EstimateMessagesTokens(msgs)
	res.TotalTokens = res.FixedTokens + res.MessageTokens

	// 可压缩 / 保留:与压缩引擎同一套切段规则(尾部活跃区原样保留)
	if len(msgs) > 0 {
		if segs, keepFrom := buildCompactSegments(msgs); len(segs) > 0 {
			res.Compactable = keepFrom
			res.Retained = len(msgs) - keepFrom
		} else {
			res.Retained = len(msgs)
		}
	}
	return res, nil
}

// disabledToolSet 把设置里的禁用工具列表转成引擎/宿主共用的集合形式。
func disabledToolSet(cfg Settings) map[string]bool {
	out := make(map[string]bool, len(cfg.DisabledTools))
	for _, d := range cfg.DisabledTools {
		out[d] = true
	}
	return out
}

// toolCallNames 取 tool_calls 里的函数名(顺序与 toolCallIDs 一致)。
func toolCallNames(v any) []string {
	var out []string
	switch arr := v.(type) {
	case []agent.ToolCall:
		for _, tc := range arr {
			out = append(out, tc.Function.Name)
		}
	case []map[string]any:
		for _, tc := range arr {
			fn, _ := tc["function"].(map[string]any)
			if n, _ := fn["name"].(string); n != "" {
				out = append(out, n)
			}
		}
	case []any:
		for _, item := range arr {
			mm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			fn, _ := mm["function"].(map[string]any)
			if n, _ := fn["name"].(string); n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}

// toolCallIDs 取 tool_calls 的 id(与 toolCallNames 一一对应)。
func toolCallIDs(v any) []string {
	var out []string
	switch arr := v.(type) {
	case []agent.ToolCall:
		for _, tc := range arr {
			out = append(out, tc.ID)
		}
	case []map[string]any:
		for _, tc := range arr {
			id, _ := tc["id"].(string)
			out = append(out, id)
		}
	case []any:
		for _, item := range arr {
			mm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			id, _ := mm["id"].(string)
			out = append(out, id)
		}
	}
	return out
}

// previewLine 把多行文本压成一行预览,超长截断。
func previewLine(s string, max int) string {
	line := firstMeaningfulText(s)
	if line == "" {
		return ""
	}
	if r := []rune(line); len(r) > max {
		return string(r[:max]) + "…"
	}
	return line
}

// firstMeaningfulText 折叠空白后的正文(system prompt 的第一段往往就是身份说明)。
func firstMeaningfulText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func runeLen(s string) int { return len([]rune(s)) }
