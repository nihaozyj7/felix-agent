package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= 增强工具测试(glob / edit) ================= */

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

/* ---------------- ls 路径过滤 ---------------- */

func TestLSPathFilter(t *testing.T) {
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
	out, err := callTool(t, "ls", ws, map[string]any{"filter": "**/*.txt"})
	if err != nil {
		t.Fatalf("ls 执行失败: %v", err)
	}
	if !strings.Contains(out, "a.txt") || !strings.Contains(out, "sub/c.txt") {
		t.Errorf("**/*.txt 应包含 a.txt 与 sub/c.txt,实际:\n%s", out)
	}
	if strings.Contains(out, "node_modules") || strings.Contains(out, "skip.txt") {
		t.Errorf("**/*.txt 不应包含 node_modules 下的文件:\n%s", out)
	}

	// 不带 ** 不递归
	out, err = callTool(t, "ls", ws, map[string]any{"filter": "*.txt"})
	if err != nil {
		t.Fatalf("ls 执行失败: %v", err)
	}
	if !strings.Contains(out, "a.txt") || strings.Contains(out, "sub/c.txt") {
		t.Errorf("*.txt 应只匹配顶层 a.txt:\n%s", out)
	}

	// 目录带 / 后缀
	out, err = callTool(t, "ls", ws, map[string]any{"filter": "**/"})
	if err != nil {
		t.Fatalf("ls 执行失败: %v", err)
	}
	if !strings.Contains(out, "sub/") || !strings.Contains(out, "sub/deep/") {
		t.Errorf("** 应输出目录(带 / 后缀):\n%s", out)
	}

	// 未匹配
	out, err = callTool(t, "ls", ws, map[string]any{"filter": "*.xyz"})
	if err != nil || !strings.Contains(out, "共 0 项") {
		t.Errorf("未匹配时应返回「共 0 项」,got %q, err=%v", out, err)
	}

	if findBuiltinTool("glob") != nil {
		t.Fatal("glob 不应再注册")
	}
	for _, args := range []map[string]any{{"type": "bad"}, {"filter": "src/["}} {
		if _, err := callTool(t, "ls", ws, args); err == nil {
			t.Fatalf("应拒绝 %v", args)
		}
	}
	out, err = callTool(t, "ls", ws, map[string]any{"filter": "**/*", "type": "dir", "depth": 0})
	if err != nil || !strings.Contains(out, "sub/") || strings.Contains(out, "deep/") || strings.Contains(out, "a.txt") {
		t.Fatalf("目录深度: %s %v", out, err)
	}
	out, err = callTool(t, "ls", ws, map[string]any{"filter": "sub/*.txt", "type": "file", "size": true, "time": true})
	if err != nil || !strings.Contains(out, "sub/c.txt\t(") || !strings.Contains(out, " bytes)\t") || strings.Contains(out, "deep/") {
		t.Fatalf("路径与元信息: %s %v", out, err)
	}
	// 无工作区且未传 path 报错
	if _, err := callTool(t, "ls", "", map[string]any{"filter": "*.go"}); err == nil {
		t.Error("无工作区且未传 path 应报错")
	}
}

/* ---------------- edit 工具 ---------------- */

func TestEditTool(t *testing.T) {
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

	// 基本替换:old → new
	write("notes.txt", "foo\nbar\nbaz\n")
	out, err := callTool(t, "edit", ws, map[string]any{"path": "notes.txt", "old": "foo", "new": "FOO"})
	if err != nil {
		t.Fatalf("edit 执行失败: %v", err)
	}
	if !strings.Contains(out, "已替换 1 处") {
		t.Errorf("应报告替换 1 处,got: %s", out)
	}
	if got := read("notes.txt"); got != "FOO\nbar\nbaz\n" {
		t.Errorf("替换结果错误:\n%q", got)
	}

	// replace_all:true 全部替换
	write("a.txt", "x x")
	if _, err := callTool(t, "edit", ws, map[string]any{"path": "a.txt", "old": "x", "new": "y", "replace_all": true}); err != nil {
		t.Fatalf("replace_all 执行失败: %v", err)
	}
	if got := read("a.txt"); got != "y y" {
		t.Errorf("replace_all 应全部替换,got %q", got)
	}

	// 同一行内多个匹配也不能默认选第一处。
	write("notes.txt", "x x")
	if _, err := callTool(t, "edit", ws, map[string]any{"path": "notes.txt", "old": "x", "new": "y"}); err == nil {
		t.Fatal("多处匹配未拒绝")
	}
	if got := read("notes.txt"); got != "x x" {
		t.Errorf("多处匹配不应改文件,got %q", got)
	}

	// old 未找到报错
	write("a.txt", "foo\n")
	if _, err := callTool(t, "edit", ws, map[string]any{"path": "a.txt", "old": "不存在的文本", "new": "X"}); err == nil {
		t.Error("old 未找到应报错")
	}

	// 缺 old / 缺 path 报错
	write("notes.txt", "x")
	if _, err := callTool(t, "edit", ws, map[string]any{"path": "notes.txt"}); err == nil {
		t.Error("缺 old 应报错")
	}
	if _, err := callTool(t, "edit", ws, map[string]any{"old": "x", "new": "y"}); err == nil {
		t.Error("缺 path 应报错")
	}

	// 工作区外路径 → 拒绝
	if _, err := callTool(t, "edit", ws, map[string]any{"path": "../evil.txt", "old": "x", "new": "y"}); err == nil || !strings.Contains(err.Error(), "工作区") {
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
