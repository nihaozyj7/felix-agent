package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/compact"
)

// mkSeg 造一个段并把它落盘到 segDir(verbatim 回查需要真文件)。
func mkSeg(t *testing.T, segDir, id, body string) compactSegment {
	t.Helper()
	if err := os.WriteFile(filepath.Join(segDir, id+".md"), []byte(body), 0o644); err != nil {
		t.Fatalf("写入段文件失败: %v", err)
	}
	return compactSegment{ID: id, Kind: "turn"}
}

// TestValidateChapterCoverage 段没被覆盖时要明确指出缺哪一段。
func TestValidateChapterCoverage(t *testing.T) {
	dir := t.TempDir()
	segs := []compactSegment{mkSeg(t, dir, "aaaa1111", "内容A"), mkSeg(t, dir, "bbbb2222", "内容B")}
	err := validateCompactChapter(`{"segments":["aaaa1111"],"goal":"g"}`, segs, dir)
	if err == nil {
		t.Fatal("缺少段覆盖时应报错")
	}
	if !strings.Contains(err.Error(), "bbbb2222") {
		t.Errorf("错误信息应指出缺失的段, got %v", err)
	}
	if err := validateCompactChapter(`{"segments":["aaaa1111","bbbb2222"],"goal":"g"}`, segs, dir); err != nil {
		t.Errorf("全部覆盖时应通过, got %v", err)
	}
}

// TestValidateChapterVerbatim verbatim 原话必须在段文件里真的存在。
func TestValidateChapterVerbatim(t *testing.T) {
	dir := t.TempDir()
	segs := []compactSegment{mkSeg(t, dir, "aaaa1111", "### 用户\n不要动 README.md 这个文件")}
	good := `{"segments":["aaaa1111"],"goal":"g","verbatim":[{"seg":"aaaa1111","quote":"不要动 README.md 这个文件"}]}`
	if err := validateCompactChapter(good, segs, dir); err != nil {
		t.Errorf("原话确实存在时应通过, got %v", err)
	}
	fake := `{"segments":["aaaa1111"],"goal":"g","verbatim":[{"seg":"aaaa1111","quote":"不要动这个 README.md 文件"}]}`
	// 语序被改写 → 不是逐字原话(也不是原文子串),必须被拒
	if err := validateCompactChapter(fake, segs, dir); err == nil {
		t.Error("改写过/缩写的原话应被拒绝")
	}
	unknown := `{"segments":["aaaa1111"],"goal":"g","verbatim":[{"seg":"zzzz","quote":"x"}]}`
	if err := validateCompactChapter(unknown, segs, dir); err == nil {
		t.Error("引用不存在的段应被拒绝")
	}
}

// verbatim 里带着 read 输出的行号前缀也应能通过回查:模型看到的是带行号的文本,
// 照抄时连行号写上很自然,而这类「永远过不了」的失败会一直催到撞上游窗口。
func TestValidateChapterVerbatimAllowsLineNumbers(t *testing.T) {
	dir := t.TempDir()
	segs := []compactSegment{mkSeg(t, dir, "aaaa1111", "### 用户\n不要动 README.md 这个文件")}
	// 模型照抄 read 输出:行号 + 原文
	quoted := `{"segments":["aaaa1111"],"goal":"g","verbatim":[{"seg":"aaaa1111","quote":"   12: 不要动 README.md 这个文件"}]}`
	if err := validateCompactChapter(quoted, segs, dir); err != nil {
		t.Errorf("带行号前缀的原话应能通过回查, got %v", err)
	}
	// 内容本身被改写时仍必须拒(剥行号不能顺带放宽逐字要求)
	rewritten := `{"segments":["aaaa1111"],"goal":"g","verbatim":[{"seg":"aaaa1111","quote":"   12: 不要动这个 README.md 文件"}]}`
	if err := validateCompactChapter(rewritten, segs, dir); err == nil {
		t.Error("剥掉行号后内容仍被改写时应拒绝")
	}
}

// 原文已不可读(压缩素材被清理)时,校验要把 compact.ErrAbort 交回去让子 agent 立刻收口,
// 而不是给一条普通错误让模型一遍遍重试。
func TestValidateChapterArchiveMissingAborts(t *testing.T) {
	dir := t.TempDir()
	seg := mkSeg(t, dir, "aaaa1111", "内容")
	raw := `{"segments":["aaaa1111"],"goal":"g","verbatim":[{"seg":"aaaa1111","quote":"内容"}]}`
	if err := os.Remove(filepath.Join(dir, "aaaa1111.md")); err != nil {
		t.Fatal(err)
	}
	err := validateCompactChapter(raw, []compactSegment{seg}, dir)
	if err == nil {
		t.Fatal("原文不可读时应报错")
	}
	if !errors.Is(err, compact.ErrAbort) {
		t.Fatalf("原文不可读应带 compact.ErrAbort(子 agent 据此立刻收口), got %v", err)
	}
}

// TestValidateChapterNoSizeGate 摘要不再有长度上限:几万 token 的历史不能被强行压成几百字符,
// 详略只由提示词决定。超长摘要只要覆盖与引用合法就应通过。
func TestValidateChapterNoSizeGate(t *testing.T) {
	dir := t.TempDir()
	segs := []compactSegment{mkSeg(t, dir, "aaaa1111", "x")}
	big := `{"segments":["aaaa1111"],"goal":"` + strings.Repeat("很长的目标", 1000) + `"}`
	if err := validateCompactChapter(big, segs, dir); err != nil {
		t.Fatalf("超长摘要不应再被拒: %v", err)
	}
}

// TestRenderCompactChapterDeterministic 同一产物渲染两次字节相等(摘要块是稳定前缀)。
func TestRenderCompactChapterDeterministic(t *testing.T) {
	ch := compactChapter{
		Goal:        "把压缩改成子 agent",
		Constraints: []string{"不要动 README.md", "  "},
		Decisions:   []string{"用独立最小循环"},
		State:       []string{"沙箱与工具已完成"},
		Artifacts:   []string{"compact/agent.go"},
		OpenItems:   []string{"接入 loop"},
		Verbatim:    []compactQuote{{Seg: "a", Quote: "用户原话"}},
	}
	a := renderCompactChapter(ch)
	b := renderCompactChapter(ch)
	if a != b {
		t.Fatal("渲染不确定")
	}
	for _, want := range []string{"## 目标", "## 硬性约束(用户原话)", "## 待办", "> 用户原话", "- 不要动 README.md"} {
		if !strings.Contains(a, want) {
			t.Errorf("渲染结果缺少 %q:\n%s", want, a)
		}
	}
	// 空段落整段省略(不留空标题)
	empty := renderCompactChapter(compactChapter{Goal: "只有目标"})
	if strings.Contains(empty, "## 待办") {
		t.Errorf("空段落不应出现标题:\n%s", empty)
	}
}

// TestParseAndRenderChapterRejectsEmpty 没有任何内容时不产出空摘要。
func TestParseAndRenderChapterRejectsEmpty(t *testing.T) {
	if _, err := parseAndRenderChapter(`{"segments":[]}`); err == nil {
		t.Fatal("空产物应被拒绝")
	}
	out, err := parseAndRenderChapter(`{"goal":"目标","state":["状态"]}`)
	if err != nil {
		t.Fatalf("合法产物理应通过: %v", err)
	}
	if !strings.Contains(out, "## 目标") || !strings.Contains(out, "## 当前状态与结论") {
		t.Errorf("渲染结果 = %q", out)
	}
}
