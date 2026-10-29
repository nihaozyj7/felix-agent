package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
)

/* ================= 记忆文件(AGENTS.md / MEMORY.md)不参与版本回退 =================
 *
 * 背景:记忆文件一旦被影子仓库跟踪,HardReset 回退会把「目标版本里不存在的」文件从工作区删除
 * (内容不同的则覆盖成旧版),用户侧表现为「回退把记忆弄丢了」。这里锁定三条不变量:
 *   1) 新提交的 tree 里不含记忆文件(不依赖工作区 .gitignore);
 *   2) 只改记忆文件时不产生提交;
 *   3) 回退前后记忆文件内容不变,且原本不存在的不会被回退「复活」。
 */

// headTreeNames 返回指定对话仓库 HEAD 提交的顶层条目名
func headTreeNames(t *testing.T, conv string) []string {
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
		t.Fatal(err)
	}
	head, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		t.Fatal(err)
	}
	tree, err := commit.Tree()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range tree.Entries {
		names = append(names, e.Name)
	}
	return names
}

func containsName(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

// legacyCommit 用「旧行为」(全量 add,不排除记忆文件)手动造一个历史提交,模拟存量老数据
func legacyCommit(t *testing.T, conv, msg string) string {
	t.Helper()
	ws, err := workspaceFor(conv)
	if err != nil {
		t.Fatal(err)
	}
	gitDir, err := gitDirFor(conv)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := ensureGitRepo(ws, gitDir)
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
	hash, err := wt.Commit(msg, &git.CommitOptions{
		Author: &object.Signature{Name: "felix", Email: "agent@felix.local", When: time.Now()},
	})
	if err != nil {
		t.Fatal(err)
	}
	return hash.String()
}

// 提交不纳入记忆文件:工作区里有 AGENTS.md / MEMORY.md 时,提交后的 tree 只含代码文件
func TestCommitWorkspaceExcludesMemoryFiles(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-memory-exclude"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	for name, body := range map[string]string{
		agentsFile: "# 指令\n",
		memoryFile: "# 记忆\n",
		"main.go":  "package main\n",
	} {
		if err := os.WriteFile(filepath.Join(ws, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := a.CommitWorkspace(conv, "第一次", "", json.RawMessage(`[]`))
	if !r.Committed {
		t.Fatalf("提交失败: %+v", r)
	}
	names := headTreeNames(t, conv)
	if !containsName(names, "main.go") {
		t.Fatalf("代码文件应被提交: %v", names)
	}
	for _, name := range memoryVCSExcluded {
		if containsName(names, name) {
			t.Fatalf("记忆文件不应进版本历史: %s 在 %v 中", name, names)
		}
	}
	// 记忆文件本身必须还在工作区里
	for _, name := range memoryVCSExcluded {
		if _, err := os.Stat(filepath.Join(ws, name)); err != nil {
			t.Fatalf("记忆文件不应被提交动作删除: %s err=%v", name, err)
		}
	}
}

// 只改记忆文件不产生提交(避免纯记忆提交污染回退历史)
func TestCommitWorkspaceMemoryOnlyChangeNoCommit(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-memory-only"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r1 := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if !r1.Committed {
		t.Fatalf("首次提交失败: %+v", r1)
	}
	if err := os.WriteFile(filepath.Join(ws, memoryFile), []byte("新记忆\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, agentsFile), []byte("# 新指令\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r2 := a.CommitWorkspace(conv, "只改记忆", "", json.RawMessage(`[{"role":"user","content":"hi"}]`))
	if r2.Committed {
		t.Fatalf("只改记忆文件不应产生提交: %+v", r2)
	}
	if r2.Hash != r1.Hash {
		t.Fatalf("无代码改动时应返回当前 HEAD: got %q want %q", r2.Hash, r1.Hash)
	}
}

// 历史遗留的已跟踪记忆文件:下次提交时从版本历史里摘除,且不在 diff 卡片里出现
func TestCommitWorkspaceDropsTrackedMemoryFiles(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-memory-legacy"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	for name, body := range map[string]string{
		agentsFile: "# 指令\n",
		memoryFile: "ab\n",
		"a.txt":    "x",
	} {
		if err := os.WriteFile(filepath.Join(ws, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	legacyCommit(t, conv, "旧提交(含记忆)")
	if names := headTreeNames(t, conv); !containsName(names, memoryFile) {
		t.Fatalf("前置条件不成立,历史里应含记忆文件: %v", names)
	}

	// 有一个真实改动 → 提交时应顺带把记忆文件摘出历史
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := a.CommitWorkspace(conv, "清理记忆跟踪", "", json.RawMessage(`[]`))
	if !r.Committed {
		t.Fatalf("有代码改动应提交: %+v", r)
	}
	names := headTreeNames(t, conv)
	for _, name := range memoryVCSExcluded {
		if containsName(names, name) {
			t.Fatalf("记忆文件应从版本历史摘除: %s 仍在 %v", name, names)
		}
	}
	if r.Diff != nil {
		for _, f := range r.Diff.Files {
			if isMemoryVCSExcluded(f.Path) {
				t.Fatalf("diff 卡片不应展示记忆文件: %+v", f)
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(ws, memoryFile)); err != nil || string(data) != "ab\n" {
		t.Fatalf("记忆内容被改动: %q err=%v", string(data), err)
	}
}

// 回退到「记忆文件尚不存在」的旧提交:记忆文件原样保留,代码回退生效
func TestRevertWorkspaceCodeKeepsMemoryFiles(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-revert-memory"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r1 := a.CommitWorkspace(conv, "第一次", "", json.RawMessage(`[]`))
	if !r1.Committed {
		t.Fatalf("首次提交失败: %+v", r1)
	}
	// 记忆文件在第一次提交之后才出现(git 语义下「目标版本里不存在」→ 会被删除)
	if err := os.WriteFile(filepath.Join(ws, memoryFile), []byte("ab\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := a.CommitWorkspace(conv, "第二次", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("第二次提交失败: %+v", r)
	}

	rv := a.RevertWorkspaceCode(conv, r1.Hash)
	if !rv.Ok {
		t.Fatalf("回退失败: %+v", rv)
	}
	if data, err := os.ReadFile(filepath.Join(ws, "plan.md")); err != nil || string(data) != "v1" {
		t.Fatalf("代码应回退到 v1: %q err=%v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(ws, memoryFile)); err != nil || string(data) != "ab\n" {
		t.Fatalf("记忆文件不应被回退删除/改写: %q err=%v", string(data), err)
	}
}

// 回退到「含旧版记忆文件」的历史提交:记忆内容不被覆盖成旧版
func TestRevertWorkspaceCodeDoesNotRollbackMemoryContent(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-revert-memory-legacy"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	if err := os.WriteFile(filepath.Join(ws, memoryFile), []byte("ab\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyHash := legacyCommit(t, conv, "旧提交(含记忆)")
	// 记忆增长到 abc、代码前进到 v2
	if err := os.WriteFile(filepath.Join(ws, memoryFile), []byte("abc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := a.CommitWorkspace(conv, "第二次", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("第二次提交失败: %+v", r)
	}
	rv := a.RevertWorkspaceCode(conv, legacyHash)
	if !rv.Ok {
		t.Fatalf("回退失败: %+v", rv)
	}
	if data, err := os.ReadFile(filepath.Join(ws, "plan.md")); err != nil || string(data) != "v1" {
		t.Fatalf("代码应回退到 v1: %q err=%v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(ws, memoryFile)); err != nil || string(data) != "abc\n" {
		t.Fatalf("记忆内容不应被回滚成旧版: %q err=%v", string(data), err)
	}
}

// 原本没有记忆文件时,回退到「历史里有记忆文件」的提交也不该让它凭空出现
func TestRevertWorkspaceCodeDoesNotResurrectMemoryFiles(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-revert-memory-resurrect"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	if err := os.WriteFile(filepath.Join(ws, memoryFile), []byte("ab\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyHash := legacyCommit(t, conv, "旧提交(含记忆)")
	// 用户删掉记忆文件,代码前进
	if err := os.Remove(filepath.Join(ws, memoryFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := a.CommitWorkspace(conv, "第二次", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("第二次提交失败: %+v", r)
	}
	if rv := a.RevertWorkspaceCode(conv, legacyHash); !rv.Ok {
		t.Fatalf("回退失败: %+v", rv)
	}
	if _, err := os.Stat(filepath.Join(ws, memoryFile)); !os.IsNotExist(err) {
		t.Fatalf("原本不存在的记忆文件不应被回退复活: err=%v", err)
	}
	if data, err := os.ReadFile(filepath.Join(ws, "plan.md")); err != nil || string(data) != "v1" {
		t.Fatalf("代码应回退到 v1: %q err=%v", string(data), err)
	}
}
