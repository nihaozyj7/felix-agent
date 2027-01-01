package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* 这一组测试针对 applyReplace 的「宽松重试」路径(精确匹配失败后逐行忽略行尾空白再试)。
 * 该路径是猜:行尾空白不同的多个等价块在文件里并存时,猜错位置的代价是整块被换掉,
 * 因此要求它「多义必须报错、重叠必须安全、降级必须出声」。 */

// 重叠命中不得 panic,也不得拼错内容。
func TestApplyReplaceFuzzyOverlapNoPanic(t *testing.T) {
	// 三行内容相同、行尾空白不同:精确匹配 "x\nx" 失败,宽松匹配会在行 0 与行 1 各命中一次(重叠)。
	content := "x  \nx  \nx  \n"
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("宽松匹配重叠命中导致 panic: %v", r)
		}
	}()
	out, _, _, err := applyReplace(content, "x\nx", "y\n", true)
	if err != nil {
		t.Logf("多义时返回错误(可接受): %v", err)
		return
	}
	// 允许成功,但内容必须完整:不得丢失任何一行,不得出现零空洞。
	if strings.Count(out, "\n") < 2 {
		t.Errorf("替换后行数异常减少: %q", out)
	}
}

// 宽松匹配命中多处且未要求全部替换时,必须报错而不是静默替换第一处。
func TestApplyReplaceFuzzyAmbiguousRejected(t *testing.T) {
	// 两个内容相同、行尾空白各异的块;old 精确匹配失败,宽松匹配会命中 2 处。
	content := "{  \n\tx()  \n}\n\n{  \n\tx()  \n}\n"
	_, _, _, err := applyReplace(content, "{\n\tx()\n}", "{}", false)
	if err == nil {
		t.Fatalf("多义宽松匹配应报错(否则可能改错位置),实际成功")
	}
	if !strings.Contains(err.Error(), "无法确定") || !strings.Contains(err.Error(), "第 1、") {
		t.Errorf("错误提示应说明命中多处并给候选行号,实际: %v", err)
	}
}

// 单义宽松匹配可以成功,但必须让调用方知道走的是宽松路径。
func TestApplyReplaceFuzzyReportsLooseMatch(t *testing.T) {
	content := "func a() {  \n\treturn  \n}\n"
	out, matched, _, err := applyReplace(content, "func a() {\n\treturn\n}", "func b() {}", false)
	if err != nil {
		t.Fatalf("单义宽松匹配应成功,实际: %v", err)
	}
	if matched != 1 {
		t.Fatalf("命中数应为 1,实际 %d", matched)
	}
	if !strings.Contains(out, "func b() {}") {
		t.Errorf("替换未生效: %q", out)
	}
}

// 端到端:edit 工具结果必须提示「按行尾空白宽松匹配」,调用方才知道需要复核。
func TestEditToolLooseMatchHint(t *testing.T) {
	ws := t.TempDir()
	full := filepath.Join(ws, "a.go")
	orig := "func a() {  \n\treturn  \n}\n"
	if err := os.WriteFile(full, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{
		"path": "a.go",
		"old":  "func a() {\n\treturn\n}",
		"new":  "func b() {}",
	}
	if _, err := callTool(t, "edit", ws, args); err == nil || !strings.Contains(err.Error(), "宽松") || readFileString(t, full) != orig {
		t.Fatalf("不应默认宽松写入: %v", err)
	}
	args["allow_trailing_space"] = true
	out, err := callTool(t, "edit", ws, args)
	if err != nil {
		t.Fatalf("编辑应成功: %v", err)
	}
	if !strings.Contains(out, "宽松") {
		t.Errorf("结果应提示走了宽松匹配,实际: %q", out)
	}
	got, err := os.ReadFile(full)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "func b() {}\n" {
		t.Errorf("写回内容不符: %q", string(got))
	}
}
