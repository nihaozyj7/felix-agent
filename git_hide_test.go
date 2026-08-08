package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= list_dir 隐藏 git 与对话数据 ================= */

// list_dir 不显示 .git 与 conversation.json,且禁止穿透列出 .git 内部
func TestListDirHidesGitAndConversation(t *testing.T) {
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

	tool := findBuiltinTool("list_dir")
	if tool == nil {
		t.Fatal("list_dir 缺失")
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
		{`/ws/.gitignore`, false},   // 文件非目录段
	}
	for _, c := range cases {
		if got := pathHasGitSegment(c.dir); got != c.want {
			t.Errorf("pathHasGitSegment(%q) = %v, want %v", c.dir, got, c.want)
		}
	}
}
