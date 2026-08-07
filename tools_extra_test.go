package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= 增强工具测试(glob / multi_edit / delete_range / move_file) ================= */

// toolWorkspaceCtx 构造带工作区的工具执行上下文
func toolWorkspaceCtx(ws string) context.Context {
	return context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
}

// marshalArgs 序列化工具调用参数
func marshalArgs(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// callTool 查找并执行内置工具
func callTool(t *testing.T, name string, ws string, args any) (string, error) {
	t.Helper()
	tool := findBuiltinTool(name)
	if tool == nil {
		t.Fatalf("工具 %s 未注册", name)
	}
	return tool.Handler(toolWorkspaceCtx(ws), marshalArgs(t, args))
}

/* ---------------- globMatch 匹配语义 ---------------- */

func TestGlobMatch(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"**/*.go", "a.go", true},
		{"**/*.go", "sub/deep/b.go", true},
		{"**/*.go", "sub/a.txt", false},
		{"*.go", "a.go", true},
		{"*.go", "sub/a.go", false}, // 不带 ** 不跨目录
		{"docs/**", "docs/a.md", true},
		{"docs/**", "docs/sub/b.md", true},
		{"docs/**", "other/a.md", false},
		{"a/**/b", "a/b", true},      // ** 匹配零段
		{"a/**/b", "a/x/b", true},    // 匹配一段
		{"a/**/b", "a/x/y/b", true},  // 匹配多段
		{"a/**/b", "a/x/y/c", false}, // 尾段不匹配
		{"a/**/b", "b", false},       // 开头缺 a
		{"file?.txt", "file1.txt", true},
		{"file?.txt", "file12.txt", false},
		{"[ab].txt", "a.txt", true},
		{"[ab].txt", "c.txt", false},
		{"**", "x", true},
		{"**", "x/y/z", true},
	}
	for _, c := range cases {
		if got := globMatch(c.pattern, c.name); got != c.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

/* ---------------- glob 工具 ---------------- */

func TestGlobTool(t *testing.T) {
	ws := t.TempDir()
	files := []string{"a.txt", "b.md", "sub/c.txt", "sub/deep/d.go", "node_modules/skip.txt"}
	for _, f := range files {
		p := filepath.Join(ws, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// ** 递归 + 跳过 node_modules
	out, err := callTool(t, "glob", ws, map[string]any{"pattern": "**/*.txt"})
	if err != nil {
		t.Fatalf("glob 执行失败: %v", err)
	}
	if !strings.Contains(out, "a.txt") || !strings.Contains(out, "sub/c.txt") {
		t.Errorf("**/*.txt 应包含 a.txt 与 sub/c.txt,实际:\n%s", out)
	}
	if strings.Contains(out, "node_modules") || strings.Contains(out, "skip.txt") {
		t.Errorf("**/*.txt 不应包含 node_modules 下的文件:\n%s", out)
	}

	// 不带 ** 不递归
	out, err = callTool(t, "glob", ws, map[string]any{"pattern": "*.txt"})
	if err != nil {
		t.Fatalf("glob 执行失败: %v", err)
	}
	if !strings.Contains(out, "a.txt") || strings.Contains(out, "sub/c.txt") {
		t.Errorf("*.txt 应只匹配顶层 a.txt:\n%s", out)
	}

	// 目录带 / 后缀
	out, err = callTool(t, "glob", ws, map[string]any{"pattern": "**/"})
	if err != nil {
		t.Fatalf("glob 执行失败: %v", err)
	}
	if !strings.Contains(out, "sub/") || !strings.Contains(out, "sub/deep/") {
		t.Errorf("** 应输出目录(带 / 后缀):\n%s", out)
	}

	// 未匹配
	out, err = callTool(t, "glob", ws, map[string]any{"pattern": "*.xyz"})
	if err != nil || !strings.Contains(out, "未找到匹配") {
		t.Errorf("未匹配时应返回「未找到匹配」,got %q, err=%v", out, err)
	}

	// pattern 为空报错
	if _, err := callTool(t, "glob", ws, map[string]any{"pattern": " "}); err == nil {
		t.Error("空 pattern 应报错")
	}

	// 无工作区且未传 dir 报错
	if _, err := callTool(t, "glob", "", map[string]any{"pattern": "*.go"}); err == nil {
		t.Error("无工作区且未传 dir 应报错")
	}
}

/* ---------------- multi_edit 工具 ---------------- */

func TestMultiEditTool(t *testing.T) {
	ws := t.TempDir()
	path := "notes.txt"
	full := filepath.Join(ws, path)
	write := func(content string) {
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		data, err := os.ReadFile(full)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	// 多处替换一次成功
	write("foo\nbar\nbaz\n")
	out, err := callTool(t, "multi_edit", ws, map[string]any{
		"path": path,
		"edits": []map[string]any{
			{"old": "foo", "new": "FOO"},
			{"old": "bar", "new": "BAR"},
		},
	})
	if err != nil {
		t.Fatalf("multi_edit 执行失败: %v", err)
	}
	if !strings.Contains(out, "2 项编辑") {
		t.Errorf("返回应提到 2 项编辑,got: %s", out)
	}
	if got := read(); got != "FOO\nBAR\nbaz\n" {
		t.Errorf("替换结果错误:\n%q", got)
	}

	// 任一编辑失败 → 整个文件保持不变(原子性)
	write("foo\nbar\n")
	if _, err := callTool(t, "multi_edit", ws, map[string]any{
		"path": path,
		"edits": []map[string]any{
			{"old": "foo", "new": "FOO"},
			{"old": "不存在的文本", "new": "X"},
		},
	}); err == nil || !strings.Contains(err.Error(), "第 2 项编辑失败") {
		t.Fatalf("应报第 2 项编辑失败,got %v", err)
	}
	if got := read(); got != "foo\nbar\n" {
		t.Errorf("失败后文件不应被改动,got %q", got)
	}

	// replace_all 一处替换多处
	write("x x x")
	out, err = callTool(t, "multi_edit", ws, map[string]any{
		"path": path,
		"edits": []map[string]any{
			{"old": "x", "new": "y", "replace_all": true},
		},
	})
	if err != nil {
		t.Fatalf("replace_all 执行失败: %v", err)
	}
	if !strings.Contains(out, "共替换 3 处") {
		t.Errorf("应报告替换 3 处,got: %s", out)
	}

	// 多处匹配且未指定 replace_all → 报错且不改文件
	write("x x")
	if _, err := callTool(t, "multi_edit", ws, map[string]any{
		"path":  path,
		"edits": []map[string]any{{"old": "x", "new": "y"}},
	}); err == nil || !strings.Contains(err.Error(), "replace_all") {
		t.Fatalf("多处匹配应提示 replace_all,got %v", err)
	}
	if got := read(); got != "x x" {
		t.Errorf("失败后文件不应被改动,got %q", got)
	}

	// edits 为空报错
	write("x")
	if _, err := callTool(t, "multi_edit", ws, map[string]any{"path": path, "edits": []any{}}); err == nil {
		t.Error("edits 为空应报错")
	}
}

/* ---------------- delete_range 工具 ---------------- */

func TestDeleteRangeTool(t *testing.T) {
	ws := t.TempDir()
	path := "code.go"
	full := filepath.Join(ws, path)
	content := "line1\nline2\nline3\nline4\nline5\n"
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	write := func(content string) {
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		data, err := os.ReadFile(full)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	// 默认 inclusive=true:连同锚行删除
	out, err := callTool(t, "delete_range", ws, map[string]any{
		"path": path, "start_anchor": "line2", "end_anchor": "line4",
	})
	if err != nil {
		t.Fatalf("delete_range 执行失败: %v", err)
	}
	if !strings.Contains(out, "第 2-4 行") || !strings.Contains(out, "剩余 2 行") {
		t.Errorf("返回应报告删除区间与剩余行数,got: %s", out)
	}
	if got := read(); got != "line1\nline5\n" {
		t.Errorf("inclusive=true 删除结果错误:\n%q", got)
	}

	// inclusive=false:保留锚行,只删中间
	write("line1\nline2\nline3\nline4\nline5\n")
	if _, err := callTool(t, "delete_range", ws, map[string]any{
		"path": path, "start_anchor": "line2", "end_anchor": "line4", "inclusive": false,
	}); err != nil {
		t.Fatalf("inclusive=false 执行失败: %v", err)
	}
	if got := read(); got != "line1\nline2\nline4\nline5\n" {
		t.Errorf("inclusive=false 删除结果错误:\n%q", got)
	}

	// 锚匹配多行 → 报错
	write("dup\ndup\nx\n")
	if _, err := callTool(t, "delete_range", ws, map[string]any{
		"path": path, "start_anchor": "dup", "end_anchor": "x",
	}); err == nil || !strings.Contains(err.Error(), "匹配到多行") {
		t.Fatalf("多行锚应报错,got %v", err)
	}

	// 锚未找到 → 报错
	write("a\nb\n")
	if _, err := callTool(t, "delete_range", ws, map[string]any{
		"path": path, "start_anchor": "a", "end_anchor": "不存在",
	}); err == nil || !strings.Contains(err.Error(), "未找到 end_anchor") {
		t.Fatalf("未找到锚应报错,got %v", err)
	}

	// 起始锚在结束锚之后 → 报错
	write("a\nb\n")
	if _, err := callTool(t, "delete_range", ws, map[string]any{
		"path": path, "start_anchor": "b", "end_anchor": "a",
	}); err == nil {
		t.Fatal("起始锚在结束锚之后应报错")
	}

	// 相邻锚 + inclusive=false → 报错
	write("a\nb\n")
	if _, err := callTool(t, "delete_range", ws, map[string]any{
		"path": path, "start_anchor": "a", "end_anchor": "b", "inclusive": false,
	}); err == nil || !strings.Contains(err.Error(), "相邻") {
		t.Fatalf("相邻锚 inclusive=false 应报错,got %v", err)
	}

	// CRLF 文件:行尾 \r 应被忽略匹配
	write("a\r\nb\r\nc\r\n")
	out, err = callTool(t, "delete_range", ws, map[string]any{
		"path": path, "start_anchor": "a", "end_anchor": "b",
	})
	if err != nil {
		t.Fatalf("CRLF 文件执行失败: %v", err)
	}
	if got := read(); got != "c\r\n" {
		t.Errorf("CRLF 文件删除结果错误:\n%q", got)
	}
}

/* ---------------- move_file 工具 ---------------- */

func TestMoveFileTool(t *testing.T) {
	ws := t.TempDir()
	src := "a.txt"
	fullSrc := filepath.Join(ws, src)
	if err := os.WriteFile(fullSrc, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 成功移动(自动建目标父目录)
	out, err := callTool(t, "move_file", ws, map[string]any{
		"source_path": src, "destination_path": "sub/b.txt",
	})
	if err != nil {
		t.Fatalf("move_file 执行失败: %v", err)
	}
	if !strings.Contains(out, "a.txt") || !strings.Contains(out, "sub/b.txt") {
		t.Errorf("返回应报告移动前后路径,got: %s", out)
	}
	if _, err := os.Stat(fullSrc); !os.IsNotExist(err) {
		t.Error("源文件应已不存在")
	}
	dst := filepath.Join(ws, "sub", "b.txt")
	data, err := os.ReadFile(dst)
	if err != nil || string(data) != "content" {
		t.Errorf("目标文件内容错误: %v", err)
	}

	// 目标已存在 → 拒绝覆盖
	if err := os.WriteFile(dst, []byte("旧内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callTool(t, "move_file", ws, map[string]any{
		"source_path": dst, "destination_path": "sub/b.txt",
	}); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("目标已存在应拒绝,got %v", err)
	}

	// 目标逃逸工作区 → 拒绝
	if _, err := callTool(t, "move_file", ws, map[string]any{
		"source_path": "sub/b.txt", "destination_path": "../evil.txt",
	}); err == nil {
		t.Fatal("目标逃逸工作区应拒绝")
	}

	// 源在工作区外(绝对路径)→ 拒绝(防止删除外部文件)
	outside := t.TempDir()
	outFile := filepath.Join(outside, "outside.txt")
	if err := os.WriteFile(outFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callTool(t, "move_file", ws, map[string]any{
		"source_path": outFile, "destination_path": "in.txt",
	}); err == nil || !strings.Contains(err.Error(), "工作区之外") {
		t.Fatalf("源在工作区外应拒绝,got %v", err)
	}
	if _, err := os.Stat(outFile); err != nil {
		t.Error("工作区外源文件不应被删除")
	}

	// 源是目录 → 拒绝
	if _, err := callTool(t, "move_file", ws, map[string]any{
		"source_path": "sub", "destination_path": "sub2",
	}); err == nil || !strings.Contains(err.Error(), "只支持文件") {
		t.Fatalf("移动目录应报错,got %v", err)
	}

	// 源不存在 → 报错
	if _, err := callTool(t, "move_file", ws, map[string]any{
		"source_path": "不存在.txt", "destination_path": "x.txt",
	}); err == nil {
		t.Fatal("源不存在应报错")
	}
}

/* ---------------- applyReplace 辅助函数 ---------------- */

func TestApplyReplace(t *testing.T) {
	// 唯一匹配
	out, n, err := applyReplace("hello world", "world", "go", false)
	if err != nil || n != 1 || out != "hello go" {
		t.Errorf("唯一匹配失败: %q, %d, %v", out, n, err)
	}
	// 多处匹配未指定 replaceAll → 报错
	if _, _, err := applyReplace("x x", "x", "y", false); err == nil {
		t.Error("多处匹配未指定 replaceAll 应报错")
	}
	// 多处匹配指定 replaceAll → 全部替换
	out, n, err = applyReplace("x x", "x", "y", true)
	if err != nil || n != 2 || out != "y y" {
		t.Errorf("replace_all 失败: %q, %d, %v", out, n, err)
	}
	// 未找到 → 报错
	if _, _, err := applyReplace("abc", "z", "y", false); err == nil {
		t.Error("未找到应报错")
	}
	// old 为空 → 报错
	if _, _, err := applyReplace("abc", "", "y", false); err == nil {
		t.Error("old 为空应报错")
	}
	// new 为空 = 删除片段
	out, n, err = applyReplace("a-b-c", "-b-", "", false)
	if err != nil || n != 1 || out != "ac" {
		t.Errorf("删除片段失败: %q, %d, %v", out, n, err)
	}
}
