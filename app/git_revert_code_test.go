package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

/* ================= 「回退到此回复」:只回退代码,不动对话快照 ================= */

// RevertWorkspaceCode 硬回退工作区文件到指定版本,且不改写当前对话快照
// (对话截断到哪条消息由前端按消息决定)。
func TestRevertWorkspaceCode(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-revert-code"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}

	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r1 := a.CommitWorkspace(conv, "第一次", "", json.RawMessage(`[{"role":"user","content":"one"}]`))
	if !r1.Committed {
		t.Fatalf("首次提交失败: %+v", r1)
	}
	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	r2 := a.CommitWorkspace(conv, "第二次", "", json.RawMessage(`[{"role":"user","content":"two"}]`))
	if !r2.Committed {
		t.Fatalf("第二次提交失败: %+v", r2)
	}

	// 记录回退前的对话快照(回退代码不应改写它)
	snapPath, err := convSnapshotPath(conv)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}

	rv := a.RevertWorkspaceCode(conv, r1.Hash)
	if !rv.Ok {
		t.Fatalf("回退失败: %+v", rv)
	}
	if data, err := os.ReadFile(filepath.Join(ws, "plan.md")); err != nil || string(data) != "v1" {
		t.Fatalf("回退后 plan = %q err=%v", string(data), err)
	}
	after, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("回退代码不应改写对话快照: before=%s after=%s", before, after)
	}

	// 短 hash 也能解析(历史数据/无改动时可能是缩写形式)
	if rv := a.RevertWorkspaceCode(conv, r2.Hash[:7]); !rv.Ok {
		t.Fatalf("短 hash 回退失败: %+v", rv)
	}
	if data, err := os.ReadFile(filepath.Join(ws, "plan.md")); err != nil || string(data) != "v2" {
		t.Fatalf("短 hash 回退后 plan = %q err=%v", string(data), err)
	}
}

// 空 hash / 不存在的版本 / 无仓库:返回错误而不 panic
func TestRevertWorkspaceCodeErrors(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-revert-code-err"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	// 还没有任何提交 → 无仓库
	if rv := a.RevertWorkspaceCode(conv, "0123456789abcdef0123456789abcdef01234567"); rv.Ok {
		t.Fatalf("无版本历史时应失败: %+v", rv)
	}
	if rv := a.RevertWorkspaceCode(conv, ""); rv.Ok || rv.Error == "" {
		t.Fatalf("空 hash 应报错: %+v", rv)
	}

	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("提交失败: %+v", r)
	}
	if rv := a.RevertWorkspaceCode(conv, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"); rv.Ok || rv.Error == "" {
		t.Fatalf("不存在的版本应报错: %+v", rv)
	}
}

// 无文件改动时 CommitWorkspace 返回当前 HEAD 的完整 hash(供前端记到消息上)
func TestCommitWorkspaceCleanReturnsFullHash(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-clean-hash"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r1 := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if !r1.Committed || len(r1.Hash) != 40 {
		t.Fatalf("首次提交 hash 应完整: %+v", r1)
	}
	// 再提交一次(无改动):仍返回完整 hash,且与实际 HEAD 一致
	r2 := a.CommitWorkspace(conv, "无改动", "", json.RawMessage(`[]`))
	if r2.Committed {
		t.Fatalf("无改动不应提交: %+v", r2)
	}
	if len(r2.Hash) != 40 {
		t.Fatalf("无改动时应返回完整 hash, got %q", r2.Hash)
	}
	if r2.Hash != r1.Hash {
		t.Fatalf("无改动时应返回当前 HEAD: got %q want %q", r2.Hash, r1.Hash)
	}
}
