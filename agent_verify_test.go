package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// 验证工作区路径安全:write_file 拒绝逃逸
func TestPathInWorkspace(t *testing.T) {
	ws := `C:\ws\conv1`
	cases := []struct {
		target string
		want   bool
	}{
		{`C:\ws\conv1`, true},
		{`C:\ws\conv1\a.txt`, true},
		{`C:\ws\conv1\sub\b.md`, true},
		{`C:\ws\conv1\..\evil.txt`, false},
		{`C:\ws\other\c.txt`, false},
		{`C:\..\..\etc\passwd`, false},
	}
	for _, c := range cases {
		if got := pathInWorkspace(ws, c.target); got != c.want {
			t.Errorf("pathInWorkspace(%q, %q) = %v, want %v", ws, c.target, got, c.want)
		}
	}
}

// 验证 go-git 提交 + 回退流程(临时工作区)
func TestGitCommitRevert(t *testing.T) {
	tmp := t.TempDir()
	file := filepath.Join(tmp, "plan.md")
	if err := os.WriteFile(file, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	gitCommitAll := func(msg string) string {
		repo, err := git.PlainInit(tmp, false)
		if err == git.ErrRepositoryAlreadyExists {
			repo, err = git.PlainOpen(tmp)
		}
		if err != nil {
			t.Fatal(err)
		}
		wt, err := repo.Worktree()
		if err != nil {
			t.Fatal(err)
		}
		if err := wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
			t.Fatal(err)
		}
		h, err := wt.Commit(msg, &git.CommitOptions{Author: &object.Signature{Name: "t", Email: "t@t", When: time.Now()}})
		if err != nil {
			t.Fatal(err)
		}
		return h.String()
	}
	gitFirstHash := func() string {
		repo, err := git.PlainOpen(tmp)
		if err != nil {
			t.Fatal(err)
		}
		iter, err := repo.Log(&git.LogOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer iter.Close()
		iter.ForEach(func(c *object.Commit) error {
			t.Logf("commit %s %s", c.Hash.String()[:7], c.Message)
			return nil
		})
		head, _ := repo.Head()
		return head.Hash().String()
	}
	gitReset := func(hash string) {
		repo, err := git.PlainOpen(tmp)
		if err != nil {
			t.Fatal(err)
		}
		wt, err := repo.Worktree()
		if err != nil {
			t.Fatal(err)
		}
		if err := wt.Reset(&git.ResetOptions{Commit: plumbing.NewHash(hash), Mode: git.HardReset}); err != nil {
			t.Fatal(err)
		}
	}

	// 首次提交
	gitCommitAll("first")
	first := gitFirstHash()
	if len(first) == 0 {
		t.Fatal("no first commit")
	}

	// 修改 + 第二次提交
	if err := os.WriteFile(file, []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAll("second")
	if got, _ := os.ReadFile(file); string(got) != "v2" {
		t.Fatal("expected v2 before revert")
	}

	// 回退到第一次提交
	gitReset(first)
	if got, _ := os.ReadFile(file); string(got) != "v1" {
		t.Fatalf("after revert want v1, got %q", got)
	}
}

// 验证 skill frontmatter 解析
func TestParseSkillFrontmatter(t *testing.T) {
	content := "---\nname: web-research\ndescription: 联网调研\n---\n# 正文\n步骤…"
	name, desc := parseSkillFrontmatter(content, "fallback")
	if name != "web-research" || desc != "联网调研" {
		t.Fatalf("got name=%q desc=%q", name, desc)
	}
	// 无 frontmatter → 回退目录名
	n2, _ := parseSkillFrontmatter("# 无 frontmatter", "mydir")
	if n2 != "mydir" {
		t.Fatalf("fallback name = %q", n2)
	}
}

// 验证 forget 空关键字被拒绝
func TestForgetEmptyKeywordRejected(t *testing.T) {
	ws := t.TempDir()
	if err := rewriteMemoryFile(ws, memoryFile, "- a\n- b\n"); err != nil {
		t.Fatal(err)
	}
	tool := findBuiltinTool("forget")
	if tool == nil {
		t.Fatal("forget tool missing")
	}
	_, err := tool.Handler(context.Background(), json.RawMessage(`{"keyword":""}`))
	if err == nil || !strings.Contains(err.Error(), "keyword") {
		t.Fatalf("expected empty keyword error, got %v", err)
	}
}

// 验证 run_command 必选参数
func TestRunCommandRequiredArgs(t *testing.T) {
	tool := findBuiltinTool("run_command")
	if tool == nil {
		t.Fatal("run_command tool missing")
	}
	// 缺 purpose / impact → 拒绝
	_, err := tool.Handler(context.Background(), json.RawMessage(`{"command":"dir"}`))
	if err == nil || !strings.Contains(err.Error(), "purpose") {
		t.Fatalf("expected purpose error, got %v", err)
	}
	_, err = tool.Handler(context.Background(), json.RawMessage(`{"command":"dir","purpose":"x"}`))
	if err == nil || !strings.Contains(err.Error(), "impact") {
		t.Fatalf("expected impact error, got %v", err)
	}
	// 危险工具标记
	if !tool.AlwaysAsk {
		t.Fatal("run_command should be AlwaysAsk")
	}
}

// 验证 show_files 附件解析与无工作区时报错
func TestShowFilesParse(t *testing.T) {
	tool := findBuiltinTool("show_files")
	if tool == nil {
		t.Fatal("show_files tool missing")
	}
	// 无工作区(空 ctx workspace)→ 相对路径解析失败
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), "")
	_, err := tool.Handler(ctx, json.RawMessage(`{"paths":["a.txt"]}`))
	if err == nil {
		t.Fatal("expected workspace error")
	}
	// 附件 JSON 解析
	atts, err := parseShowFilesResult(`[{"path":"C:\\ws\\a.txt","name":"a.txt","size":10}]`, "")
	if err != nil || len(atts) != 1 || atts[0].Name != "a.txt" {
		t.Fatalf("parse atts failed: %v %v", atts, err)
	}
}
