package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// compactChapter 是压缩子 agent 输出的交接纪要结构。
type compactChapter struct {
	Segments     []string          `json:"segments"`
	Goal         string            `json:"goal"`
	Constraints  []compactItem     `json:"constraints"`
	Decisions    []compactItem     `json:"decisions"`
	Completed    []compactItem     `json:"completed"`
	CurrentState []compactItem     `json:"currentState"`
	OpenItems    []compactItem     `json:"openItems"`
	Artifacts    []compactArtifact `json:"artifacts"`
}

type compactItem struct {
	Text       string   `json:"text"`
	Sources    []string `json:"sources"`
	Confidence string   `json:"confidence,omitempty"` // confirmed | uncertain
}

type compactArtifact struct {
	Path        string   `json:"path"`
	Description string   `json:"description"`
	Sources     []string `json:"sources"`
}

// validateCompactChapter 校验产物结构、输入段覆盖及每条信息的来源。
func validateCompactChapter(raw string, segs []compactSegment, _ string) error {
	var ch compactChapter
	if err := json.Unmarshal([]byte(raw), &ch); err != nil {
		return fmt.Errorf("产物不是合法 JSON: %v", err)
	}
	if strings.TrimSpace(ch.Goal) == "" && len(ch.Constraints)+len(ch.Decisions)+len(ch.Completed)+len(ch.CurrentState)+len(ch.OpenItems)+len(ch.Artifacts) == 0 {
		return fmt.Errorf("产物为空：goal 或至少一条结构化记录必须有内容")
	}
	valid := make(map[string]bool, len(segs))
	for _, s := range segs {
		valid[s.ID] = true
	}
	have := make(map[string]bool, len(ch.Segments))
	for _, id := range ch.Segments {
		have[strings.TrimSpace(id)] = true
	}
	var missing []string
	for _, s := range segs {
		if !have[s.ID] {
			missing = append(missing, s.ID+"("+s.Rel()+")")
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("还有段没有被覆盖:%s。请读完并列入 segments", strings.Join(missing, "、"))
	}
	checkItems := func(label string, items []compactItem) error {
		for i, item := range items {
			if strings.TrimSpace(item.Text) == "" {
				return fmt.Errorf("%s[%d].text 不能为空", label, i)
			}
			if len(item.Sources) == 0 {
				return fmt.Errorf("%s[%d] 必须标注 sources", label, i)
			}
			seenSources := make(map[string]bool, len(item.Sources))
			for _, id := range item.Sources {
				if !valid[id] {
					return fmt.Errorf("%s[%d] 引用了未知段 %q", label, i, id)
				}
				if seenSources[id] {
					return fmt.Errorf("%s[%d] 重复引用来源段 %q", label, i, id)
				}
				seenSources[id] = true
			}
			if item.Confidence != "" && item.Confidence != "confirmed" && item.Confidence != "uncertain" {
				return fmt.Errorf("%s[%d].confidence 只能是 confirmed 或 uncertain", label, i)
			}
		}
		return nil
	}
	for _, section := range []struct {
		label string
		items []compactItem
	}{
		{"constraints", ch.Constraints},
		{"decisions", ch.Decisions},
		{"completed", ch.Completed},
		{"currentState", ch.CurrentState},
		{"openItems", ch.OpenItems},
	} {
		if err := checkItems(section.label, section.items); err != nil {
			return err
		}
	}
	for i, a := range ch.Artifacts {
		if strings.TrimSpace(a.Path) == "" || strings.TrimSpace(a.Description) == "" {
			return fmt.Errorf("artifacts[%d] 必须包含 path 和 description", i)
		}
		if len(a.Sources) == 0 {
			return fmt.Errorf("artifacts[%d] 必须标注 sources", i)
		}
		seenSources := make(map[string]bool, len(a.Sources))
		for _, id := range a.Sources {
			if !valid[id] {
				return fmt.Errorf("artifacts[%d] 引用了未知段 %q", i, id)
			}
			if seenSources[id] {
				return fmt.Errorf("artifacts[%d] 重复引用来源段 %q", i, id)
			}
			seenSources[id] = true
		}
	}
	return nil
}

func renderCompactChapter(ch compactChapter) string {
	var b strings.Builder
	writeSection := func(title string, lines []compactItem) {
		var kept []string
		for _, item := range lines {
			text := strings.TrimSpace(item.Text)
			if text == "" {
				continue
			}
			line := "- " + text
			if item.Confidence == "uncertain" {
				line += "（未确认）"
			}
			if len(item.Sources) > 0 {
				line += " [来源: " + strings.Join(item.Sources, ", ") + "]"
			}
			kept = append(kept, line)
		}
		if len(kept) == 0 {
			return
		}
		b.WriteString("## " + title + "\n" + strings.Join(kept, "\n") + "\n\n")
	}
	if goal := strings.TrimSpace(ch.Goal); goal != "" {
		b.WriteString("## 目标\n" + goal + "\n\n")
	}
	writeSection("硬性约束", ch.Constraints)
	writeSection("已确认的决定", ch.Decisions)
	writeSection("已完成", ch.Completed)
	writeSection("当前状态", ch.CurrentState)
	artifacts := make([]compactItem, 0, len(ch.Artifacts))
	for _, a := range ch.Artifacts {
		artifacts = append(artifacts, compactItem{Text: a.Path + "：" + a.Description, Sources: a.Sources})
	}
	writeSection("关键产物", artifacts)
	writeSection("待办", ch.OpenItems)
	return strings.TrimSpace(b.String())
}

func parseAndRenderChapter(raw string) (string, error) {
	var ch compactChapter
	if err := json.Unmarshal([]byte(raw), &ch); err != nil {
		return "", err
	}
	out := renderCompactChapter(ch)
	if out == "" {
		return "", fmt.Errorf("产物渲染后为空")
	}
	return out, nil
}
