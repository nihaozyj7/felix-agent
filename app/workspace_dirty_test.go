package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

/* ================= 对话级脏文件记录 ================= */

// toolCtxOf 造一个带对话 id 与工作区的工具上下文
func toolCtxOf(conv, ws string) context.Context {
	ctx := context.WithValue(context.Background(), agentCtxKey("convId"), conv)
	return context.WithValue(ctx, agentCtxKey("workspace"), ws)
}

// TestDirtyStateAccumulate 登记去重 / 未知标记 / take 清空
func TestDirtyStateAccumulate(t *testing.T) {
	conv := "conv-dirty-unit"
	noteDirtyPath(conv, "a.txt")
	noteDirtyPath(conv, "./a.txt") // 同一条,去掉 ./ 后应去重
	noteDirtyPath(conv, "sub/b.md")
	noteDirtyPath(conv, "../escape.txt") // 工作区外,忽略
	paths, unknown := takeDirty(conv)
	if unknown {
		t.Fatal("未执行命令时不应标记 unknown")
	}
	if len(paths) != 2 {
		t.Fatalf("应登记 2 条,实得 %v", paths)
	}
	if p, u := takeDirty(conv); len(p) != 0 || u {
		t.Fatalf("take 后应清空,实得 %v unknown=%v", p, u)
	}

	noteDirtyUnknown(conv)
	if _, u := takeDirty(conv); !u {
		t.Fatal("unknown 标记丢失")
	}
}

// TestNoteToolWorkspaceChange 写工具登记相对路径,run_command 记 unknown
func TestNoteToolWorkspaceChange(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-dirty-tool"
	ws := a.CreateWorkspace(conv)
	ctx := toolCtxOf(conv, ws)

	// 成功执行的 write → 登记相对路径
	args := json.RawMessage(`{"path":"notes/a.md","content":"hi"}`)
	if _, err := a.executeTool(ctx, "write", args); err != nil {
		t.Fatalf("write 失败: %v", err)
	}
	// 失败的工具不应登记
	if _, err := a.executeTool(ctx, "write", json.RawMessage(`{"path":"","content":"x"}`)); err == nil {
		t.Fatal("空 path 的 write 应失败")
	}
	// 只读工具不登记
	if _, err := a.executeTool(ctx, "ls", json.RawMessage(`{}`)); err != nil {
		t.Logf("ls 返回错误(无关): %v", err)
	}

	paths, unknown := takeDirty(conv)
	if unknown {
		t.Fatal("只调用了 write/ls,不应标记 unknown")
	}
	if len(paths) != 1 || paths[0] != "notes/a.md" {
		t.Fatalf("应只登记 notes/a.md,实得 %v", paths)
	}

	// 命令执行 → unknown
	if _, err := a.executeTool(ctx, shellToolName(), json.RawMessage(
		`{"command":"echo hi"}`)); err != nil {
		t.Fatalf("命令执行失败: %v", err)
	}
	if _, u := takeDirty(conv); !u {
		t.Fatal("执行命令后应标记 unknown")
	}
}

// 协同 agent(cl-*)写工具改过的文件,脏路径必须记在主对话名下:
// 记在 cl-* 桶里主对话永远取不到,协同产出就进不了版本历史(长期停在「未跟踪」)。
func TestNoteToolWorkspaceChangeCollabMapsToOwner(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	mainConv := "conv-dirty-main"
	agentConv := "cl-dirty-agent"
	ws := a.CreateWorkspace(mainConv)
	collabOwners.Store(agentConv, mainConv)
	t.Cleanup(func() { collabOwners.Delete(agentConv) })

	if _, err := a.executeTool(toolCtxOf(agentConv, ws), "write",
		json.RawMessage(`{"path":"collab/out.md","content":"x"}`)); err != nil {
		t.Fatalf("协同 agent 写文件失败: %v", err)
	}
	paths, unknown := takeDirty(mainConv)
	if unknown {
		t.Fatal("只有写工具,不应标记 unknown")
	}
	if len(paths) != 1 || paths[0] != "collab/out.md" {
		t.Fatalf("脏路径应记在主对话名下,实得 %v", paths)
	}
	if p, u := takeDirty(agentConv); len(p) != 0 || u {
		t.Fatalf("协同 agent 桶里不该留下脏路径: %v unknown=%v", p, u)
	}
}

// TestCommitWorkspaceOnlyDirtyPaths 只提交本轮写工具碰过的文件,
// 用户自己放进工作区的无关文件不被拉进版本历史
func TestCommitWorkspaceOnlyDirtyPaths(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-dirty-commit"
	ws := a.CreateWorkspace(conv)

	// 用户手动放进来的文件(不经工具),mtime 是新的
	if err := os.WriteFile(filepath.Join(ws, "unrelated.log"), []byte("noise"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 本轮 agent 只写了 work.txt
	if _, err := a.executeTool(toolCtxOf(conv, ws), "write",
		json.RawMessage(`{"path":"work.txt","content":"v1"}`)); err != nil {
		t.Fatal(err)
	}
	r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if !r.Committed {
		t.Fatalf("应产生提交: %+v", r)
	}
	tracked := trackedNames(t, repoOfApp(t, conv))
	if !tracked["work.txt"] {
		t.Fatal("写工具改过的文件应进版本库")
	}
	if tracked["unrelated.log"] {
		t.Fatal("本轮未触碰的无关文件不应进版本库")
	}
}

// TestCommitWorkspaceUnknownChangeFallsBack 执行过命令时回退到遍历兜底,
// 命令间接改动的文件也能进版本库
func TestCommitWorkspaceUnknownChangeFallsBack(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-dirty-fallback"
	ws := a.CreateWorkspace(conv)

	ctx := toolCtxOf(conv, ws)
	if _, err := a.executeTool(ctx, shellToolName(), json.RawMessage(
		`{"command":"echo x"}`)); err != nil {
		t.Fatalf("命令执行失败: %v", err)
	}
	// 命令「顺带」产生的文件(测试里直接写,模拟命令的副作用)
	if err := os.WriteFile(filepath.Join(ws, "generated.txt"), []byte("out"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if !r.Committed {
		t.Fatalf("应产生提交: %+v", r)
	}
	tracked := trackedNames(t, repoOfApp(t, conv))
	if !tracked["generated.txt"] {
		t.Fatal("遍历兜底应把命令产生的文件纳入提交")
	}
}
