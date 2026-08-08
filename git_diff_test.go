package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= 对话结束 diff(CommitWorkspace 返回本轮文件变更) ================= */

// 对话结束 diff:提交后返回本轮文件变更(前端展示在对话末尾的可折叠卡片数据源)
func TestCommitWorkspaceReturnsDiff(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-diff"
	a.CreateWorkspace(conv)
	ws := a.GetWorkspace(conv)

	// 首次提交:无父提交 → 无对比基准,不应有 diff
	r1 := a.CommitWorkspace(conv, "首次", "摘要", json.RawMessage(`[]`))
	if !r1.Committed {
		t.Fatalf("首次提交失败: %+v", r1)
	}
	if r1.Diff != nil {
		t.Fatalf("首次提交不应有 diff, got %+v", r1.Diff)
	}

	// 修改一个文件 + 新增一个文件
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("line1\nline2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "b.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r2 := a.CommitWorkspace(conv, "改动", "摘要", json.RawMessage(`[]`))
	if !r2.Committed || r2.Diff == nil {
		t.Fatalf("第二次提交应返回 diff: %+v", r2)
	}
	if r2.Diff.Total != 2 {
		t.Fatalf("应有两个变更文件, got %d (%+v)", r2.Diff.Total, r2.Diff.Files)
	}
	var aDiff, bDiff *FileDiff
	for i := range r2.Diff.Files {
		switch r2.Diff.Files[i].Path {
		case "a.txt":
			aDiff = &r2.Diff.Files[i]
		case "b.txt":
			bDiff = &r2.Diff.Files[i]
		}
	}
	if aDiff == nil || bDiff == nil {
		t.Fatalf("缺少 a.txt/b.txt: %+v", r2.Diff.Files)
	}
	if aDiff.Added != 3 || aDiff.Removed != 0 {
		t.Fatalf("a.txt 应为 +3 行, got +%d -%d", aDiff.Added, aDiff.Removed)
	}
	if bDiff.Added != 1 {
		t.Fatalf("b.txt 应为 +1 行, got +%d", bDiff.Added)
	}
	if !strings.Contains(aDiff.Diff, "+line2") {
		t.Fatalf("a.txt diff 内容缺失: %q", aDiff.Diff)
	}
	// conversation.json 是内部快照,不应出现在 diff 里
	for _, f := range r2.Diff.Files {
		if f.Path == convSnapshotFile {
			t.Fatalf("conversation.json 不应出现在 diff: %+v", f)
		}
	}

	// 第三次:快照(conversation.json)时间戳变化仍会提交,但快照被排除后 diff 应为空
	r3 := a.CommitWorkspace(conv, "无改动", "摘要", json.RawMessage(`[]`))
	if r3.Diff == nil {
		t.Fatal("快照变化应产生 diff 对象")
	}
	if r3.Diff.Total != 0 || len(r3.Diff.Files) != 0 {
		t.Fatalf("仅快照变化时 diff 应为空: %+v", r3.Diff)
	}
}

// 行数统计:unified diff 中排除 ---/+++ 头,只数真正的新增/删除行
func TestDiffLineCounts(t *testing.T) {
	text := "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-old\n+new\n context\n"
	added, removed := diffLineCounts(text)
	if added != 1 || removed != 1 {
		t.Fatalf("added=%d removed=%d, want 1/1", added, removed)
	}
}
