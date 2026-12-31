package main

import (
	"encoding/json"
	"errors"
	"fmt"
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
	Kind string `json:"kind"` // "system" | "tools" | "summary" | "user" | "assistant" | "tool"
	/* Label 只写「Kind 说不了的那部分」:类型徽标已经写明用户/助手/工具结果,
	 * 这里再写一次就成了「用户 用户 …」「工具 工具 schema ×15」的重复。
	 * 空字符串 = 无需补充,前端只渲染徽标。 */
	Label   string `json:"label"`
	Tokens  int    `json:"tokens"`  // 估算 token
	Chars   int    `json:"chars"`   // 字符数(schema 项为 0)
	Preview string `json:"preview"` // 单行预览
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

// ContextInspectDetail 清单某一项的全文(点开某一行时按需取,清单本身只带预览)。
type ContextInspectDetail struct {
	Index     int    `json:"index"`
	Kind      string `json:"kind"`
	Label     string `json:"label"`
	Tokens    int    `json:"tokens"`
	Chars     int    `json:"chars"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"` // 超长截断(极端大的工具结果)
}

// inspectPreviewChars 单条消息预览的字符上限:清单是用来「看清在吃什么」的,
// 不是读全文的入口(全文点开某一行再看,见 InspectContextDetail)。
const inspectPreviewChars = 160

// inspectDetailChars 单条详情返回的字符上限:再大的结果也不值得整份塞进 WebView,
// 超出的部分是工具结果的极端情况(正常结果早已落 toolcache)。
const inspectDetailChars = 200_000

// inspectInput 组装上下文清单所需的全部素材(与真实发送同一条链路)。
type inspectInput struct {
	model        string
	limit        int
	thresholdPct float64
	system       string
	schemas      []map[string]any
	msgs         []map[string]any
}

// inspectInput 按「当前实际上下文」的载荷准备素材。手动压缩与本接口共用同一份载荷,
// 面板显示的东西因此与压缩真正处理的东西严格同源。
func (a *App) inspectInput(req ContextCompressRequest) (inspectInput, error) {
	convId := strings.TrimSpace(req.ConvId)
	if convId == "" {
		return inspectInput{}, errors.New("缺少对话 id")
	}
	cfg := a.loadSettings()
	in := inspectInput{
		// 模型取值必须与真实请求同一个入口 resolveModel:只认 DefaultModel 时,
		// 默认模型为空 + 模型列表非空会得到空串 → 窗口按 128K 兜底,面板的窗口/触发线与实际差数倍。
		model:        resolveModel(req.Model, cfg),
		limit:        req.MaxContextTokens,
		thresholdPct: cfg.CompressThreshold,
	}
	if in.limit <= 0 {
		in.limit = modelCtxLimit(cfg, in.model)
	}

	// 固定开销:system prompt(与引擎同一个构建入口)+ 工具 schema(与引擎同一过滤口径)
	ws, _ := workspaceIfRegistered(convId)
	in.system = agent.BuildAgentSystem(cfg.agentConfig(), ws, a)
	// 精简档位按与引擎相同的判定显式传入(不能读别人的包级开关):先取完整 schema,
	// 固定开销超线再按精简档重取,面板展示的才是这一轮真正会发送的工具描述。
	in.schemas = a.ToolSchemas(disabledToolSet(cfg), in.model, false)
	if agent.SchemaNeedsCompact(in.schemas, in.limit) {
		in.schemas = a.ToolSchemas(disabledToolSet(cfg), in.model, true)
	}

	in.msgs = agent.BuildAgentMessages(req.History, req.CompactedSummary, req.CompactedCount, "")
	// 空 prompt 会让组装函数补一条「继续」兜底消息(续跑语义)。面板看的是
	// 「下一轮真正会发的内容」,那条补位只是为了构造合法请求,不属于上下文构成。
	if n := len(in.msgs); n > 0 {
		if c, _ := in.msgs[n-1]["content"].(string); c == agent.ContinuePrompt {
			in.msgs = in.msgs[:n-1]
		}
	}
	return in, nil
}

// InspectContext 返回当前上下文的占用概况与构成清单。
// 载荷与手动压缩同一个结构:前端把将要发送的历史、摘要块与覆盖条数一起带过来。
func (a *App) InspectContext(req ContextCompressRequest) (ContextInspectResult, error) {
	in, err := a.inspectInput(req)
	if err != nil {
		return ContextInspectResult{}, err
	}
	items, _ := inspectEntries(in)
	systemTokens := agent.EstimateMessagesTokens([]map[string]any{{"role": "system", "content": in.system}})
	schemaTokens := agent.EstimateToolSchemasTokens(in.schemas)
	messageTokens := agent.EstimateMessagesTokens(in.msgs)

	res := ContextInspectResult{
		Model:         in.model,
		Limit:         in.limit,
		ThresholdPct:  in.thresholdPct,
		FixedTokens:   systemTokens + schemaTokens,
		SystemTokens:  systemTokens,
		SchemaTokens:  schemaTokens,
		MessageTokens: messageTokens,
		TotalTokens:   systemTokens + schemaTokens + messageTokens,
		MessageCount:  len(in.msgs),
		Empty:         len(in.msgs) == 0,
		Items:         items,
	}
	if res.ThresholdPct > 0 && res.ThresholdPct <= 100 {
		res.TriggerTokens = int(float64(in.limit) * res.ThresholdPct / 100)
	}

	// 可压缩 / 保留:与压缩引擎同一套切段规则(尾部活跃区原样保留)
	if len(in.msgs) > 0 {
		if segs, keepFrom := buildCompactSegments(in.msgs); len(segs) > 0 {
			res.Compactable = keepFrom
			res.Retained = len(in.msgs) - keepFrom
		} else {
			res.Retained = len(in.msgs)
		}
	}
	return res, nil
}

// InspectContextDetail 取清单某一项的全文(前端点开某一行时调用)。
// 下标基于 InspectContext 的 Items 顺序:素材与组装方式完全相同,下标天然对齐。
func (a *App) InspectContextDetail(req ContextCompressRequest, index int) (ContextInspectDetail, error) {
	in, err := a.inspectInput(req)
	if err != nil {
		return ContextInspectDetail{}, err
	}
	items, texts := inspectEntries(in)
	if index < 0 || index >= len(items) {
		return ContextInspectDetail{}, fmt.Errorf("没有这一项(下标 %d,共 %d 项)", index, len(items))
	}
	item := items[index]
	text := texts[index]
	out := ContextInspectDetail{
		Index:  index,
		Kind:   item.Kind,
		Label:  item.Label,
		Tokens: item.Tokens,
		Chars:  item.Chars,
		Text:   text,
	}
	if r := []rune(text); len(r) > inspectDetailChars {
		out.Text = string(r[:inspectDetailChars]) + "\n…(篇幅过长,已截断)"
		out.Truncated = true
	}
	return out, nil
}

// inspectEntries 把素材拆成「清单项」与「各项全文」两份下标一一对应的切片。
// 两者必须同源生成:分开各算一遍迟早会因为某处特判而错位,详情就会张冠李戴。
func inspectEntries(in inspectInput) ([]ContextInspectItem, []string) {
	items := make([]ContextInspectItem, 0, len(in.msgs)+2)
	texts := make([]string, 0, len(in.msgs)+2)

	if in.system != "" {
		items = append(items, ContextInspectItem{
			Kind: "system", Tokens: agent.EstimateMessagesTokens(
				[]map[string]any{{"role": "system", "content": in.system}}),
			Chars:   runeLen(in.system),
			Preview: previewLine(in.system, inspectPreviewChars),
		})
		texts = append(texts, in.system)
	}
	if len(in.schemas) > 0 {
		items = append(items, ContextInspectItem{
			Kind:   "tools",
			Label:  "schema ×" + strconv.Itoa(len(in.schemas)),
			Tokens: agent.EstimateToolSchemasTokens(in.schemas),
		})
		texts = append(texts, schemasDetail(in.schemas))
	}

	// 逐条消息:tool 结果按 callId 找回工具名(「read」比「工具结果」有用得多)
	toolNames := make(map[string]string)
	for _, m := range in.msgs {
		role, _ := m["role"].(string)
		content, _ := m["content"].(string)
		item := ContextInspectItem{Kind: role, Chars: runeLen(content), Preview: previewLine(content, inspectPreviewChars)}
		detail := content
		switch role {
		case "user":
			// 类型徽标已写「用户」,label 留空:再写一遍就是「用户 用户 …」
		case "assistant":
			if names := toolCallNames(m["tool_calls"]); len(names) > 0 {
				item.Label = "调用 " + strings.Join(names, ", ")
				detail = appendToolCallsDetail(content, m["tool_calls"])
				for i, id := range toolCallIDs(m["tool_calls"]) {
					if i < len(names) {
						toolNames[id] = names[i]
					}
				}
			}
		case "tool":
			id, _ := m["tool_call_id"].(string)
			item.Label = toolNames[id]
		default:
			item.Label = role
		}
		if isSummaryMessage(m) {
			item.Kind = "summary"
			item.Label = ""
		}
		item.Tokens = agent.EstimateMessagesTokens([]map[string]any{m})
		items = append(items, item)
		texts = append(texts, detail)
	}
	return items, texts
}

// schemasDetail 工具 schema 的全文(就是随请求发出去的那份 JSON)。
func schemasDetail(schemas []map[string]any) string {
	b, err := json.MarshalIndent(schemas, "", "  ")
	if err != nil {
		return ""
	}
	return string(b)
}

// appendToolCallsDetail 把一次工具调用的参数拼到助手正文下面(详情里要能看清调了什么)。
func appendToolCallsDetail(content string, calls any) string {
	var b strings.Builder
	b.WriteString(content)
	for i, name := range toolCallNames(calls) {
		args := ""
		if raw := toolCallArguments(calls); i < len(raw) {
			args = raw[i]
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("—— 调用 " + name + " ——\n")
		b.WriteString(args)
	}
	return b.String()
}

// toolCallArguments 取 tool_calls 里各项的参数原文(与 toolCallNames 顺序一致)。
func toolCallArguments(v any) []string {
	var out []string
	switch arr := v.(type) {
	case []agent.ToolCall:
		for _, tc := range arr {
			out = append(out, tc.Function.Arguments)
		}
	case []any:
		for _, item := range arr {
			mm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			fn, _ := mm["function"].(map[string]any)
			s, _ := fn["arguments"].(string)
			out = append(out, s)
		}
	}
	return out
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
