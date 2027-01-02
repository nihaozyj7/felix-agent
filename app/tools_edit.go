package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sergi/go-diff/diffmatchpatch"
)

func registerEditTool() {
	const fields = `
		"old":{"type":"string","minLength":1,"description":"原文,默认要求唯一匹配"},
		"new":{"type":"string","description":"替换内容;删除片段显式传空字符串"},
		"replace_all":{"type":"boolean","description":"全部替换(非重叠,单次最多 10 万处)"},
		"occurrence":{"type":"integer","minimum":1,"description":"只替换第几处,从 1 开始,与 replace_all 互斥"}`
	registerTool(&Tool{
		Name: "edit",
		Schema: json.RawMessage(`{
			"type":"object",
			"properties":{
				"path":{"type":"string","description":"文件路径(相对工作区或绝对路径,工作区外需确认)"},
				"allow_trailing_space":{"type":"boolean","description":"显式允许精确匹配失败时按整行忽略行尾空白,默认不写入宽松候选"},
                "expected_version":{"type":"string","minLength":1,"description":"仅在原文件版本与此值一致时编辑"},` + fields + `,
				"edits":{"type":"array","minItems":1,"maxItems":100,"description":"同文件批量替换,与顶层 old/new 二选一;按原文匹配,不可重叠,全部成功才写入",
					"items":{"type":"object","properties":{` + fields + `},"required":["old","new"],"additionalProperties":false}}
			},
			"required":["path"]
		}`),
		Handler: handleEdit,
	})
}

type editItem struct {
	Old        string  `json:"old"`
	New        *string `json:"new"`
	ReplaceAll bool    `json:"replace_all"`
	Occurrence *int    `json:"occurrence"`
}

func handleEdit(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		editItem
		AllowTrailingSpace bool       `json:"allow_trailing_space"`
		Path               string     `json:"path"`
		ExpectedVersion    *string    `json:"expected_version"`
		Edits              []editItem `json:"edits"`
	}
	if err := decodeToolArgs(args, &p); err != nil {
		return "", err
	}
	if p.Edits == nil {
		p.Edits = []editItem{p.editItem}
	} else if p.editItem != (editItem{}) {
		return "", fmt.Errorf("edits 与顶层 old/new/replace_all/occurrence 不能同时使用")
	}
	if len(p.Edits) == 0 || len(p.Edits) > 100 {
		return "", fmt.Errorf("edits 需含 1~100 项")
	}
	for i, item := range p.Edits {
		if item.Old == "" {
			return "", fmt.Errorf("第 %d 项缺少非空 old,文件未修改", i+1)
		}
		if item.New == nil {
			return "", fmt.Errorf(`第 %d 项 new 必须是字符串,删除请显式传 "new":""`, i+1)
		}
	}
	return mutateFile(ctx, p.Path, "edit", p.ExpectedVersion, func(data []byte, _ bool) ([]byte, string, error) {
		if err := requireUTF8Text(p.Path, data); err != nil {
			return nil, "", err
		}
		if bytes.IndexByte(data, 0) >= 0 {
			return nil, "", fmt.Errorf("%s 包含 NUL,拒绝编辑二进制文件", p.Path)
		}
		before := string(data)
		out, stats, err := applyEdits(before, p.Edits)
		if err != nil {
			return nil, "", err
		}
		if stats.loose && !p.AllowTrailingSpace {
			return nil, "", fmt.Errorf("仅按行尾空白宽松匹配到候选,未修改文件;请核对原文或显式传 allow_trailing_space:true")
		}
		if out == before {
			return nil, "", fmt.Errorf("替换后内容未变化,未写入")
		}
		msg := fmt.Sprintf("%s: 已替换 %d 处", p.Path, stats.replaced)
		msg += editLineSummary(before, out)
		msg += " (原文第 " + strings.Join(stats.lines, "、") + " 行)"
		if stats.loose {
			msg += "(已按行尾空白宽松匹配,请复核)"
		}
		return []byte(out), msg, nil
	})
}

// 按整份文件比较，每个不同的行编码成一个符文；同一行的多处替换只算一次。
// 统计只用于展示，限制工作量，超预算时只返回已有的替换次数。
func editLineSummary(before, after string) string {
	if strings.Count(before, "\n")+strings.Count(after, "\n") > 100_000 {
		return ""
	}
	dmp := diffmatchpatch.New()
	dmp.DiffTimeout = 40 * time.Millisecond
	a, b, _ := dmp.DiffLinesToRunes(before, after)
	start := time.Now()
	diffs := dmp.DiffMainRunes(a, b, false)
	if time.Since(start) >= dmp.DiffTimeout {
		return ""
	}
	var added, removed int
	for _, d := range diffs {
		switch d.Type {
		case diffmatchpatch.DiffInsert:
			added += utf8.RuneCountInString(d.Text)
		case diffmatchpatch.DiffDelete:
			removed += utf8.RuneCountInString(d.Text)
		}
	}
	return fmt.Sprintf(" (行变更 +%d -%d)", added, removed)
}

// editView 只用作搜索。offset 记录每个搜索边界在原文中的字节位置,确保
// CRLF/LF 混排时既能发现全部候选,又不会改动命中范围外的字节。
type editView struct {
	text   string
	offset []int
}

func newEditView(s string, loose bool) editView {
	if !loose && !strings.Contains(s, "\r\n") {
		return editView{text: s}
	}
	var b strings.Builder
	b.Grow(len(s))
	off := make([]int, 0, len(s)+1)
	for pos := 0; pos < len(s); {
		line, _, nl := strings.Cut(s[pos:], "\n")
		end := pos + len(line)
		if nl {
			line = strings.TrimSuffix(line, "\r")
		}
		if loose {
			line = strings.TrimRight(line, " \t")
		}
		b.WriteString(line)
		for i := 0; i < len(line); i++ {
			off = append(off, pos+i)
		}
		if nl {
			// 替换块末尾未指定换行时,保留原换行(包括 CR)。
			at := end
			if at > pos && s[at-1] == '\r' {
				at--
			}
			off = append(off, at)
			b.WriteByte('\n')
		}
		pos = end + 1
	}
	return editView{text: b.String(), offset: append(off, len(s))}
}

func (v editView) original(i int) int {
	if v.offset == nil {
		return i
	}
	return v.offset[i]
}

type editSpan struct{ start, end, item int }
type editStats struct {
	lines             []string
	matched, replaced int
	loose             bool
}

// applyReplace 是单项替换与批量替换共用算法的便捷入口。
func applyReplace(content, old, replacement string, all bool) (string, int, int, error) {
	out, stats, err := applyEdits(content, []editItem{{Old: old, New: &replacement, ReplaceAll: all}})
	return out, stats.matched, stats.replaced, err
}

// 所有匹配都在同一快照上完成,不让前一项替换出来的文本被后一项再次改写。
func applyEdits(content string, items []editItem) (string, editStats, error) {
	body := strings.TrimPrefix(content, "\ufeff")
	bom := content[:len(content)-len(body)]
	style := detectEOL(body)
	view := newEditView(body, false)
	var fallback *editView
	var spans []editSpan
	var stats editStats
	insert := make([]string, len(items))
	for i, it := range items {
		if it.New == nil {
			return "", stats, fmt.Errorf(`第 %d 项 new 必须是字符串,删除请显式传 "new":""`, i+1)
		}
		if strings.ContainsRune(*it.New, 0) {
			return "", stats, fmt.Errorf("第 %d 项 new 不能含 NUL", i+1)
		}
		if it.Old == "" {
			return "", stats, fmt.Errorf("第 %d 项 old 不能为空,请先 read 核对原文", i+1)
		}
		if it.Occurrence != nil && (*it.Occurrence < 1 || it.ReplaceAll) {
			return "", stats, fmt.Errorf("第 %d 项 occurrence 必须从 1 开始且不能与 replace_all 同用", i+1)
		}
		needle := normalizeEOL(it.Old)
		insert[i] = expandEOL(normalizeEOL(*it.New), style)
		hits, err := view.find(needle, it, i, false, &spans)
		if hits == 0 && strings.Contains(needle, "\n") {
			if fallback == nil {
				v := newEditView(body, true)
				fallback = &v
			}
			looseNeedle := newEditView(it.Old, true).text
			if strings.TrimSpace(looseNeedle) != "" {
				hits, err = fallback.find(looseNeedle, it, i, true, &spans)
				stats.loose = true
			}
		}
		stats.matched += hits
		if err != nil {
			return "", stats, fmt.Errorf("第 %d 项: %w", i+1, err)
		}
		if hits == 0 {
			return "", stats, fmt.Errorf("第 %d 项未找到要替换的内容,请 read 核对原文(行尾 %s%s)", i+1, eolName(style), editMissHint(body, it.Old))
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var b strings.Builder
	b.WriteString(bom)
	prev := 0
	for j, s := range spans {
		if s.start < prev {
			return "", stats, fmt.Errorf("第 %d 项与第 %d 项编辑区间重叠,未写入", spans[j-1].item+1, s.item+1)
		}
		if b.Len()+s.start-prev+len(insert[s.item]) > editMaxBytes {
			return "", stats, fmt.Errorf("编辑结果超过 2MB")
		}
		if j < 8 {
			stats.lines = append(stats.lines, strconv.Itoa(1+strings.Count(body[:s.start], "\n")))
		} else if j == 8 {
			stats.lines = append(stats.lines, "…")
		}
		b.WriteString(body[prev:s.start])
		b.WriteString(insert[s.item])
		prev = s.end
	}
	b.WriteString(body[prev:])
	if b.Len() > editMaxBytes {
		return "", stats, fmt.Errorf("编辑结果超过 2MB")
	}
	stats.replaced = len(spans)
	return b.String(), stats, nil
}

// 默认连重叠候选也要判歧义;全部替换只取不相交区间。错误信息仅展示前几个行号。
func (v editView) find(needle string, it editItem, item int, loose bool, spans *[]editSpan) (int, error) {
	var lines []string
	count := 0
	for pos := 0; pos < len(v.text); {
		idx := strings.Index(v.text[pos:], needle)
		if idx < 0 {
			break
		}
		start := pos + idx
		end := start + len(needle)
		pos = start + 1
		if loose && ((start > 0 && v.text[start-1] != '\n') || (end < len(v.text) && v.text[end] != '\n' && !strings.HasSuffix(needle, "\n"))) {
			continue
		}
		count++
		if it.ReplaceAll {
			pos = end
		} else if it.Occurrence != nil {
			if count != *it.Occurrence {
				continue
			}
		} else {
			lines = append(lines, strconv.Itoa(1+strings.Count(v.text[:start], "\n")))
			if count == 8 {
				break
			}
			if count > 1 {
				continue
			}
		}
		if len(*spans) >= 100000 {
			return count, fmt.Errorf("替换数量超过 10 万处,请缩小范围")
		}
		*spans = append(*spans, editSpan{v.original(start), v.original(end), item})
		if it.Occurrence != nil {
			break
		}
	}
	if count > 0 && it.Occurrence != nil && *it.Occurrence > count {
		return count, fmt.Errorf("仅匹配 %d 处,occurrence 超出范围", count)
	}
	if len(lines) > 1 {
		more := ""
		if count == 8 {
			more = "至少"
		}
		return count, fmt.Errorf("原文%s匹配 %d 处(第 %s 行),无法确定目标,请 read 后补充上下文、指定 occurrence 或传 replace_all:true", more, count, strings.Join(lines, "、"))
	}
	return count, nil
}
