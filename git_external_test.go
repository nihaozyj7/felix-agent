package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

/* ================= 内置回退 git 元数据外置(影子仓库) ================= */

// 工作区不生成 .git,git 元数据位于 %AppData%\bee\git\<convId>,删除对话时一并清理。
func TestGitMetadataExternal(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-ext"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if !r.Committed {
		t.Fatalf("提交失败: %+v", r)
	}

	// 工作区下不应出现 .git(与用户自身版本管理隔离)
	if _, err := os.Stat(filepath.Join(ws, ".git")); !os.IsNotExist(err) {
		t.Fatalf("工作区不应有 .git, err=%v", err)
	}

	// 元数据目录应存在且含对象库/HEAD
	gitDir, err := gitDirFor(conv)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"objects", "refs", "HEAD"} {
		if _, err := os.Stat(filepath.Join(gitDir, p)); err != nil {
			t.Fatalf("gitDir 缺 %s: %v", p, err)
		}
	}

	// 删除对话后 git 元数据目录一并清理
	deleteWorkspaceNow(conv)
	if _, err := os.Stat(gitDir); !os.IsNotExist(err) {
		t.Fatalf("删除后 gitDir 应被清理, err=%v", err)
	}
}

// 影子仓库下回退仍完整可用(提交 → 历史 → 硬回退恢复文件)。
func TestGitExternalRevert(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-ext-revert"
	ws := a.CreateWorkspace(conv)
	msgs := json.RawMessage(`[{"role":"user","content":"hi"}]`)

	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r1 := a.CommitWorkspace(conv, "第一次", "", msgs)
	if !r1.Committed {
		t.Fatalf("首次提交失败: %+v", r1)
	}
	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r2 := a.CommitWorkspace(conv, "第二次", "", msgs); !r2.Committed {
		t.Fatalf("第二次提交失败: %+v", r2)
	}
	if got := len(a.ListWorkspaceCommits(conv)); got != 2 {
		t.Fatalf("提交历史数 = %d, want 2", got)
	}
	rv := a.RevertWorkspace(conv, r1.Hash)
	if !rv.Ok {
		t.Fatalf("回退失败: %+v", rv)
	}
	data, err := os.ReadFile(filepath.Join(ws, "plan.md"))
	if err != nil || string(data) != "v1" {
		t.Fatalf("回退后 plan = %q err=%v", string(data), err)
	}
	// 回退后工作区仍无 .git
	if _, err := os.Stat(filepath.Join(ws, ".git")); !os.IsNotExist(err) {
		t.Fatalf("回退后工作区不应有 .git, err=%v", err)
	}
}

/* ================= 对话快照外置 ================= */

// 对话快照不落在工作区,存于 %AppData%\bee\conversations\<convId>.json;
// 回退按 commit 关联快照恢复对话,删除对话时一并清理。
func TestConversationSnapshotExternal(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-snap"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}

	// 保存快照 → 不在工作区,在 conversations 目录
	if r := a.SaveConversation(conv, "标题", "摘要", json.RawMessage(`[{"role":"user","content":"hi"}]`)); !r.Ok {
		t.Fatalf("保存快照失败: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(ws, convSnapshotFile)); !os.IsNotExist(err) {
		t.Fatalf("工作区不应有 conversation.json, err=%v", err)
	}
	snapPath, err := convSnapshotPath(conv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(snapPath); err != nil {
		t.Fatalf("快照应存于 conversations 目录: %v", err)
	}

	// LoadConversation 读回
	if got := a.LoadConversation(conv); got.Title != "标题" {
		t.Fatalf("LoadConversation title = %q", got.Title)
	}

	// 提交 + 回退:快照按 commit 关联
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r1 := a.CommitWorkspace(conv, "第一次", "", json.RawMessage(`[{"role":"user","content":"one"}]`))
	if !r1.Committed {
		t.Fatalf("首次提交失败: %+v", r1)
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r2 := a.CommitWorkspace(conv, "第二次", "", json.RawMessage(`[{"role":"user","content":"two"}]`)); !r2.Committed {
		t.Fatalf("第二次提交失败: %+v", r2)
	}

	// 回退到第一次 → 恢复第一次关联的快照
	rv := a.RevertWorkspace(conv, r1.Hash)
	if !rv.Ok || rv.Snapshot == nil || rv.Snapshot.Title != "第一次" {
		t.Fatalf("回退应恢复第一次的快照: %+v", rv)
	}
	// 当前快照也同步回退
	if cur := a.LoadConversation(conv); cur.Title != "第一次" {
		t.Fatalf("当前快照应同步回退, got title=%q", cur.Title)
	}

	// 删除对话后快照一并清理
	deleteWorkspaceNow(conv)
	if _, err := os.Stat(snapPath); !os.IsNotExist(err) {
		t.Fatalf("删除后快照应被清理, err=%v", err)
	}
}
