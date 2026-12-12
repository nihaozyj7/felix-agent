package main

import (
	"encoding/json"
	"strconv"
	"strings"
)

/* ================= 表单回答:前端 → 模型的回传格式 =================
 *
 * 前端把回答按题结构化回传(JSON),宿主渲染成带 id 的可读文本再交给模型。
 * 此前是扁平的「标题：值」多行文本,选项里含冒号/换行时无法判定归属、
 * 模型也拿不到稳定可解析的字段。非 JSON 的旧格式(纯文本)原样返回,保持兼容。
 *
 * 回传结构(字段全部可省略):
 *   { "cancelled": bool,
 *     "answers": [ { "id","title","type","values":[...],"note","skipped","required" } ],
 *     "note": "末尾自由输入的补充说明" }
 */

// formAnswerItem 单题回答
type formAnswerItem struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Type     string   `json:"type"`    // single / multi / text
	Values   []string `json:"values"`  // 选中项或输入内容(空 = 未填)
	Note     string   `json:"note"`    // 本题补充说明(目前 UI 未单独提供,预留)
	Skipped  bool     `json:"skipped"` // 条件题未显示给用户
	Required bool     `json:"required"`
}

// formAnswerPayload 一次提交或取消的完整回传
type formAnswerPayload struct {
	Cancelled bool             `json:"cancelled"`
	Answers   []formAnswerItem `json:"answers"`
	Note      string           `json:"note"`
}

// formTypeLabel 题型的中文短label(single/multi/text)
func formTypeLabel(t string) string {
	switch t {
	case "single":
		return "单选"
	case "multi":
		return "多选"
	case "text":
		return "文本"
	default:
		return ""
	}
}

// formAnswerLine 单题渲染成一行: `- [id] 标题 · 单选 · 必填 → 值`
func formAnswerLine(it formAnswerItem) string {
	var b strings.Builder
	title := it.Title
	if title == "" {
		title = it.ID
	}
	b.WriteString("- [")
	b.WriteString(it.ID)
	b.WriteString("] ")
	b.WriteString(title)
	if lbl := formTypeLabel(it.Type); lbl != "" {
		b.WriteString(" · ")
		b.WriteString(lbl)
	}
	if it.Required {
		b.WriteString(" · 必填")
	}
	switch {
	case it.Skipped:
		b.WriteString(" → (条件不满足,未向用户展示)")
	case len(it.Values) == 0:
		b.WriteString(" → (未填写)")
	default:
		b.WriteString(" → ")
		b.WriteString(strings.Join(it.Values, ";"))
	}
	if note := strings.TrimSpace(it.Note); note != "" {
		b.WriteString(" · 该题补充:")
		b.WriteString(note)
	}
	return b.String()
}

// renderFormAnswers 把前端回传的 JSON 渲染成给模型的可读文本。
// ok=false 表示传入的不是结构化格式(旧前端/纯文本),调用方应原样使用 raw。
func renderFormAnswers(raw string) (text string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") {
		return raw, false
	}
	var p formAnswerPayload
	if err := json.Unmarshal([]byte(trimmed), &p); err != nil {
		return raw, false
	}
	// 三个字段全空:不是我们的结构化格式,原样返回
	if !p.Cancelled && p.Answers == nil && strings.TrimSpace(p.Note) == "" {
		return raw, false
	}

	filled := 0
	for _, it := range p.Answers {
		if len(it.Values) > 0 {
			filled++
		}
	}

	var b strings.Builder
	if p.Cancelled {
		b.WriteString("用户取消了本次提问(已填写的内容未提交、不代表用户确认):")
	} else {
		b.WriteString("用户提交了表单回答:")
	}
	if len(p.Answers) > 0 {
		b.WriteString("\n共 ")
		b.WriteString(strconv.Itoa(len(p.Answers)))
		b.WriteString(" 题,其中 ")
		b.WriteString(strconv.Itoa(filled))
		b.WriteString(" 题有内容。")
	}
	for _, it := range p.Answers {
		b.WriteString("\n")
		b.WriteString(formAnswerLine(it))
	}
	if note := strings.TrimSpace(p.Note); note != "" {
		b.WriteString("\n补充说明:")
		b.WriteString(note)
	}
	if p.Cancelled {
		b.WriteString("\n请勿假定上述内容已被确认;需要这些信息时重新提问,或按不依赖它们的方式继续。")
	}
	return b.String(), true
}

// formAnswersForModel 把前端回传解析成给模型的结论文本。
// 空回传(超时自动跳过/前端无有效载荷)也返回可读说明而不是错误:
// 这类情形不是工具失败,模型应据此决定换一种问法或继续。
func formAnswersForModel(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "用户没有填写本次提问(表单已跳过)。如需这些信息,请用更少、更具体的问题再问一次,或按当前信息继续。"
	}
	if text, ok := renderFormAnswers(raw); ok {
		return text
	}
	return raw
}
