package main

import (
	"strings"
	"testing"
)

func TestValidateChapterCoverage(t *testing.T) {
	segs := []compactSegment{{ID: "aaaa1111", Kind: "turn"}, {ID: "bbbb2222", Kind: "turn"}}
	err := validateCompactChapter(`{"segments":["aaaa1111"],"goal":"g"}`, segs, "")
	if err == nil || !strings.Contains(err.Error(), "bbbb2222") {
		t.Fatalf("应指出缺失段，got %v", err)
	}
}

func TestValidateChapterSources(t *testing.T) {
	segs := []compactSegment{{ID: "aaaa1111"}}
	good := `{"segments":["aaaa1111"],"goal":"目标","constraints":[{"text":"不得修改 README","sources":["aaaa1111"]}]}`
	if err := validateCompactChapter(good, segs, ""); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"segments":["aaaa1111"],"goal":"g","decisions":[{"text":"决定","sources":[]}]}`,
		`{"segments":["aaaa1111"],"goal":"g","decisions":[{"text":"决定","sources":["nope"]}]}`,
		`{"segments":["aaaa1111"],"goal":"g","decisions":[{"text":"决定","sources":["aaaa1111"],"confidence":"maybe"}]}`,
		`{"segments":["aaaa1111"],"goal":"g","decisions":[{"text":"决定","sources":["aaaa1111","aaaa1111"]}]}`,
		`{"segments":["aaaa1111"],"goal":"g","artifacts":[{"path":"x","description":"y","sources":[]}]}`,
		`{"segments":["aaaa1111"],"goal":"g","artifacts":[{"path":"x","description":"y","sources":["aaaa1111","aaaa1111"]}]}`,
	} {
		if err := validateCompactChapter(raw, segs, ""); err == nil {
			t.Errorf("应拒绝无效结构: %s", raw)
		}
	}
}

func TestRenderCompactChapterDeterministic(t *testing.T) {
	ch := compactChapter{Goal: "目标", Constraints: []compactItem{{Text: "不得修改 README", Sources: []string{"a"}}}, Completed: []compactItem{{Text: "测试通过", Sources: []string{"b"}}}, CurrentState: []compactItem{{Text: "状态未知", Sources: []string{"b"}, Confidence: "uncertain"}}, Artifacts: []compactArtifact{{Path: "x.go", Description: "核心实现", Sources: []string{"a"}}}, OpenItems: []compactItem{{Text: "复核", Sources: []string{"b"}}}}
	a, b := renderCompactChapter(ch), renderCompactChapter(ch)
	if a != b {
		t.Fatal("渲染不确定")
	}
	for _, want := range []string{"## 目标", "## 硬性约束", "## 已完成", "## 当前状态", "未确认", "来源: b", "x.go：核心实现", "## 待办"} {
		if !strings.Contains(a, want) {
			t.Errorf("缺少 %q:\n%s", want, a)
		}
	}
}

func TestParseAndRenderChapterRejectsEmpty(t *testing.T) {
	if _, err := parseAndRenderChapter(`{"segments":[]}`); err == nil {
		t.Fatal("空产物应拒绝")
	}
	out, err := parseAndRenderChapter(`{"goal":"目标","currentState":[{"text":"状态","sources":["x"]}]}`)
	if err != nil || !strings.Contains(out, "## 当前状态") {
		t.Fatalf("解析渲染失败: %q, %v", out, err)
	}
}
