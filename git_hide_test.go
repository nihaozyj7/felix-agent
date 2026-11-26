package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= ls 隐藏 git 与对话数据 ================= */

// ls 不显示 .git 与 conversation.json,且禁止穿透列出 .git 内部
func TestLsHidesGitAndConversation(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	// 构造工作区:普通文件 + 子目录 + .git(假装版本库)+ 对话快照
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, ".git", "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".git", "HEAD"), []byte("ref: refs/heads/main"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, convSnapshotFile), []byte(`{"messages":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	tool := findBuiltinTool("ls")
	if tool == nil {
		t.Fatal("ls 缺失")
	}
	res, err := tool.Handler(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "a.txt") || !strings.Contains(res, "sub/") {
		t.Fatalf("应包含普通条目: %q", res)
	}
	if strings.Contains(res, ".git") {
		t.Fatalf("不应显示 .git: %q", res)
	}
	if strings.Contains(res, convSnapshotFile) {
		t.Fatalf("不应显示对话快照: %q", res)
	}
	if !strings.Contains(res, "已隐藏 2 项") {
		t.Fatalf("应提示隐藏数量: %q", res)
	}

	// 直接列出 .git 内部 → 拒绝(路径段含 .git)
	if _, err := tool.Handler(ctx, json.RawMessage(`{"path":".git"}`)); err == nil || !strings.Contains(err.Error(), "git 内部目录") {
		t.Fatalf(".git 应被拒绝, err=%v", err)
	}
	if _, err := tool.Handler(ctx, json.RawMessage(`{"path":".git/objects"}`)); err == nil || !strings.Contains(err.Error(), "git 内部目录") {
		t.Fatalf(".git/objects 应被拒绝, err=%v", err)
	}
}

// pathHasGitSegment:任一路径段为 .git 即判定为 git 内部
func TestPathHasGitSegment(t *testing.T) {
	cases := []struct {
		dir  string
		want bool
	}{
		{`C:\ws`, false},
		{`C:\ws\docs`, false},
		{`C:\ws\.git`, true},
		{`C:\ws\.git\objects`, true},
		{`/ws/.git/refs/heads`, true},
		{`/ws/mygit/notes`, false}, // 名字含 git 但不是 .git 段
		{`/ws/.gitignore`, false},  // 文件非目录段
	}
	for _, c := range cases {
		if got := pathHasGitSegment(c.dir); got != c.want {
			t.Errorf("pathHasGitSegment(%q) = %v, want %v", c.dir, got, c.want)
		}
	}
}

/* ================= ls 递归 depth 与 .gitignore 过滤 ================= */

// ls depth:缺省不递归,1=一层子目录,负数=无限递归
func TestLsRecursiveDepth(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	mk := func(p, content string) {
		full := filepath.Join(ws, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("a.txt", "x")
	mk("sub/b.txt", "y")
	mk("sub/deep/c.txt", "z")
	tool := findBuiltinTool("ls")

	// 缺省:不递归,只列直接子项
	res, err := tool.Handler(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "a.txt") || !strings.Contains(res, "sub/") {
		t.Fatalf("缺省应只列直接子项: %q", res)
	}
	if strings.Contains(res, "b.txt") {
		t.Fatalf("缺省不应出现子目录内容: %q", res)
	}
	// depth=1:含一层子目录内容
	res, err = tool.Handler(ctx, json.RawMessage(`{"depth":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "sub/b.txt") {
		t.Fatalf("depth=1 应含 sub/b.txt: %q", res)
	}
	if strings.Contains(res, "deep/c.txt") {
		t.Fatalf("depth=1 不应含 deep/c.txt: %q", res)
	}
	// depth=-1:无限递归
	res, err = tool.Handler(ctx, json.RawMessage(`{"depth":-1}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "sub/deep/c.txt") {
		t.Fatalf("depth=-1 应含 deep/c.txt: %q", res)
	}
}

// ls 与版本管理同口径:无 .gitignore 时也按内置默认清单过滤(node_modules/dist 不再罗列),
// 被过滤条目计入「已隐藏」而非静默消失
func TestLsBuiltinIgnoreFilter(t *testing.T) {
	isolateUserGitConfig(t)
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	mk := func(p, content string) {
		full := filepath.Join(ws, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("node_modules/lib/index.js", "x")
	mk("dist/out.js", "x")
	mk("src/a.go", "package main")
	tool := findBuiltinTool("ls")

	res, err := tool.Handler(ctx, json.RawMessage(`{"depth":-1}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res, "node_modules") || strings.Contains(res, "dist") {
		t.Fatalf("node_modules/dist 命中内置清单,不应罗列: %q", res)
	}
	if !strings.Contains(res, "src/a.go") {
		t.Fatalf("应包含 src/a.go: %q", res)
	}
	if !strings.Contains(res, "已隐藏 2 项") {
		t.Fatalf("被过滤目录应计入已隐藏: %q", res)
	}
}

// ls 默认按 .gitignore 过滤被排除的文件/路径
func TestLsGitignoreFilter(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	mk := func(p, content string) {
		full := filepath.Join(ws, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk(".gitignore", "build/\n*.log\n")
	mk("build/x.txt", "x")
	mk("src/a.go", "package main")
	mk("notes.md", "n")
	mk("tmp/err.log", "e")
	tool := findBuiltinTool("ls")

	// 缺省不递归:被排除的直接子项不显示
	res, err := tool.Handler(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res, "build/") {
		t.Fatalf("build/ 应被 gitignore 过滤: %q", res)
	}
	if strings.Contains(res, "err.log") {
		t.Fatalf("*.log 应被过滤: %q", res)
	}
	if !strings.Contains(res, "notes.md") || !strings.Contains(res, "src/") {
		t.Fatalf("应包含未排除项: %q", res)
	}
	// 递归时同样过滤
	res, err = tool.Handler(ctx, json.RawMessage(`{"depth":-1}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res, "build") {
		t.Fatalf("递归时 build 应被过滤: %q", res)
	}
	if !strings.Contains(res, "src/a.go") {
		t.Fatalf("递归时应含 src/a.go: %q", res)
	}
}
