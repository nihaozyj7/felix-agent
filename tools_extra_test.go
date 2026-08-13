package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= 增强工具测试(glob / multi_edit) ================= */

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
	full := func(p string) string { return filepath.Join(ws, p) }
	write := func(p, content string) {
		if err := os.WriteFile(full(p), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(p string) string {
		data, err := os.ReadFile(full(p))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	// 同一 path 重复出现 → 多条编辑顺序应用
	write("notes.txt", "foo\nbar\nbaz\n")
	out, err := callTool(t, "multi_edit", ws, map[string]any{"args": []map[string]any{
		{"path": "notes.txt", "old": "foo", "new": "FOO"},
		{"path": "notes.txt", "old": "bar", "new": "BAR"},
	}})
	if err != nil {
		t.Fatalf("multi_edit 执行失败: %v", err)
	}
	if !strings.Contains(out, "2 项编辑") {
		t.Errorf("返回应提到 2 项编辑,got: %s", out)
	}
	if got := read("notes.txt"); got != "FOO\nBAR\nbaz\n" {
		t.Errorf("替换结果错误:\n%q", got)
	}

	// 任一编辑失败 → 所有文件保持不变(原子性)
	write("a.txt", "foo\n")
	write("b.txt", "bar\n")
	_, err = callTool(t, "multi_edit", ws, map[string]any{"args": []map[string]any{
		{"path": "a.txt", "old": "foo", "new": "FOO"},
		{"path": "b.txt", "old": "不存在的文本", "new": "X"},
	}})
	if err == nil || !strings.Contains(err.Error(), "第 2 项") {
		t.Fatalf("应报第 2 项编辑失败,got %v", err)
	}
	if got := read("a.txt"); got != "foo\n" {
		t.Errorf("原子性:第 1 个文件不应被写盘,got %q", got)
	}
	if got := read("b.txt"); got != "bar\n" {
		t.Errorf("第 2 个文件不应被改动,got %q", got)
	}

	// 多文件一次编辑成功
	write("a.txt", "x x")
	write("b.txt", "hello")
	out, err = callTool(t, "multi_edit", ws, map[string]any{"args": []map[string]any{
		{"path": "a.txt", "old": "x", "new": "y", "replace_all": true},
		{"path": "b.txt", "old": "hello", "new": "hi"},
	}})
	if err != nil {
		t.Fatalf("多文件 multi_edit 失败: %v", err)
	}
	if !strings.Contains(out, "a.txt") || !strings.Contains(out, "b.txt") {
		t.Errorf("返回应提及两个文件,got: %s", out)
	}
	if got := read("a.txt"); got != "y y" {
		t.Errorf("a.txt 应全部替换,got %q", got)
	}
	if got := read("b.txt"); got != "hi" {
		t.Errorf("b.txt 替换错误,got %q", got)
	}

	// 多处匹配且未指定 replace_all → 默认只替换第一处
	write("notes.txt", "x x")
	out, err = callTool(t, "multi_edit", ws, map[string]any{"args": []map[string]any{
		{"path": "notes.txt", "old": "x", "new": "y"},
	}})
	if err != nil {
		t.Fatalf("多处匹配默认替换第一处应成功,got %v", err)
	}
	if !strings.Contains(out, "共替换 1 处") {
		t.Errorf("应报告替换 1 处,got: %s", out)
	}
	if got := read("notes.txt"); got != "y x" {
		t.Errorf("默认应只替换第一处,got %q", got)
	}

	// 空数组 / 缺 old 报错
	if _, err := callTool(t, "multi_edit", ws, map[string]any{"args": []map[string]any{}}); err == nil {
		t.Error("空数组应报错")
	}
	if _, err := callTool(t, "multi_edit", ws, map[string]any{"args": []map[string]any{
		{"path": "notes.txt"},
	}}); err == nil {
		t.Error("缺 old 应报错")
	}

	// 工作区外路径 → 拒绝
	if _, err := callTool(t, "multi_edit", ws, map[string]any{"args": []map[string]any{
		{"path": "../evil.txt", "old": "x", "new": "y"},
	}}); err == nil || !strings.Contains(err.Error(), "工作区") {
		t.Fatalf("expected workspace error, got %v", err)
	}
}

// 防御回归:所有内置工具 parameters 必须有顶层 type。DeepSeek V4 对请求体做
// 强类型反序列化(serde),缺字段直接 400(如 missing field type);历史版本
// 曾因部分工具 schema 漏写 type 导致带 tools 的请求必 400。
func TestBuiltinToolSchemasHaveType(t *testing.T) {
	schemas := builtinToolSchemas()
	if len(schemas) == 0 {
		t.Fatal("builtinToolSchemas 返回空")
	}
	for _, tool := range schemas {
		fn, ok := tool["function"].(map[string]any)
		if !ok {
			t.Fatalf("工具缺少 function 对象: %v", tool)
		}
		name, _ := fn["name"].(string)
		params, ok := fn["parameters"].(map[string]any)
		if !ok {
			t.Errorf("工具 %s 的 parameters 不是对象", name)
			continue
		}
		if ptype, _ := params["type"].(string); ptype == "" {
			t.Errorf("工具 %s 的 parameters 缺少顶层 type: %v", name, params)
		}
	}
}

