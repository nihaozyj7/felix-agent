package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"errors"

	"github.com/go-git/go-git/v5"
)

/* ================= 提交候选集(mtime 预筛) ================= */

// repoOfApp 打开对话的影子仓库;未建仓时跳过
func repoOfApp(t *testing.T, conv string) *git.Repository {
	t.Helper()
	ws, err := workspaceFor(conv)
	if err != nil {
		t.Fatal(err)
	}
	gitDir, err := gitDirFor(conv)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := openWorkspaceRepo(ws, gitDir)
	if err != nil {
		t.Fatalf("打开仓库失败: %v", err)
	}
	return repo
}

// trackedNames 索引里已跟踪的路径集合
func trackedNames(t *testing.T, repo *git.Repository) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, p := range trackedPaths(repo) {
		out[p] = true
	}
	return out
}

// TestCommitCandidatesMtimeFilter 只有 mtime 晚于 since 的文件进候选
func TestCommitCandidatesMtimeFilter(t *testing.T) {
	dir := t.TempDir()
	oldFile := filepath.Join(dir, "old.txt")
	newFile := filepath.Join(dir, "new.txt")
	for _, p := range []string{oldFile, newFile} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(oldFile, past, past); err != nil {
		t.Fatal(err)
	}
	changed, removed := commitCandidates(dir, time.Now().Add(-time.Hour), nil)
	if len(removed) != 0 {
		t.Fatalf("无索引时不应有删除候选: %v", removed)
	}
	if len(changed) != 1 || changed[0] != "new.txt" {
		t.Fatalf("候选应为 [new.txt],实得 %v", changed)
	}
}

// TestCommitCandidatesDeletion 索引里有、磁盘上没了的文件作为删除候选
func TestCommitCandidatesDeletion(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, removed := commitCandidates(dir, time.Now().Add(time.Hour), []string{"keep.txt", "gone.txt"})
	if len(removed) != 1 || removed[0] != "gone.txt" {
		t.Fatalf("删除候选应为 [gone.txt],实得 %v", removed)
	}
}

// TestCommitCandidatesRespectsGitignore 候选集与影子仓库同一套忽略口径
func TestCommitCandidatesRespectsGitignore(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("skip/\n*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "skip"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"skip/a.txt", "b.log", "c.txt"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	changed, _ := commitCandidates(dir, time.Time{}, nil)
	if len(changed) != 2 {
		t.Fatalf("应只剩 c.txt 与 .gitignore,实得 %v", changed)
	}
	for _, p := range changed {
		if p == "b.log" || p == "skip/a.txt" {
			t.Fatalf("被忽略的路径不应进候选: %v", changed)
		}
	}
}

// TestCommitWorkspaceDetectsDeletion 删除的文件会进入提交并从索引消失
func TestCommitWorkspaceDetectsDeletion(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-del"
	ws := a.CreateWorkspace(conv)
	msgs := json.RawMessage(`[]`)
	for _, n := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(ws, n), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if r := a.CommitWorkspace(conv, "首次", "", msgs); !r.Committed {
		t.Fatalf("首次提交失败: %+v", r)
	}
	if err := os.Remove(filepath.Join(ws, "b.txt")); err != nil {
		t.Fatal(err)
	}
	r := a.CommitWorkspace(conv, "删除", "", msgs)
	if !r.Committed {
		t.Fatalf("删除应产生提交: %+v", r)
	}
	tracked := trackedNames(t, repoOfApp(t, conv))
	if tracked["b.txt"] {
		t.Fatal("删除的文件仍留在索引里")
	}
	if !tracked["a.txt"] {
		t.Fatal("未删除的文件不应掉出索引")
	}
}

// TestCommitWorkspaceTouchNoCommit mtime 变了但内容没变时不产生空提交
func TestCommitWorkspaceTouchNoCommit(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-touch"
	ws := a.CreateWorkspace(conv)
	msgs := json.RawMessage(`[]`)
	target := filepath.Join(ws, "a.txt")
	if err := os.WriteFile(target, []byte("same"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := a.CommitWorkspace(conv, "首次", "", msgs); !r.Committed {
		t.Fatalf("首次提交失败: %+v", r)
	}
	now := time.Now()
	if err := os.Chtimes(target, now, now); err != nil {
		t.Fatal(err)
	}
	r := a.CommitWorkspace(conv, "touch", "", msgs)
	if r.Committed {
		t.Fatalf("内容未变不应产生提交: %+v", r)
	}
	if r.Hash == "" {
		t.Fatal("无改动时应返回当前 HEAD 供前端记录锚点")
	}
}

// TestCommitWorkspaceUpdatesChangedFile 修改内容后正常进入下一次提交
func TestCommitWorkspaceUpdatesChangedFile(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-update"
	ws := a.CreateWorkspace(conv)
	msgs := json.RawMessage(`[]`)
	target := filepath.Join(ws, "a.txt")
	if err := os.WriteFile(target, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := a.CommitWorkspace(conv, "首次", "", msgs); !r.Committed {
		t.Fatalf("首次提交失败: %+v", r)
	}
	if err := os.WriteFile(target, []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := a.CommitWorkspace(conv, "改动", "", msgs)
	if !r.Committed {
		t.Fatalf("改动应产生提交: %+v", r)
	}
	if r.Diff == nil || r.Diff.Total != 1 || r.Diff.Files[0].Path != "a.txt" {
		t.Fatalf("本轮 diff 应只含 a.txt: %+v", r.Diff)
	}
	if r.Diff != nil && r.Diff.Files[0].Added != 1 {
		t.Fatalf("diff 新增行数应为 1: %+v", r.Diff.Files[0])
	}
}

var _ = errors.Is
