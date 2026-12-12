package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

/* ================= 回退不得碰未跟踪文件(P0 回归) =================
 *
 * 曾经用 go-git 的 HardReset 实现回退:它不做任何忽略过滤,会把工作区里所有
 * 「不在索引里」的文件删掉 —— node_modules/、dist/、.venv/、用户的 .env,
 * 以及 .gitignore 本身。下面这些用例是那次事故的护栏。
 */

// writeWSFile 在工作区里写一个文件(自动建父目录)
func writeWSFile(t *testing.T, ws, rel, content string) string {
	t.Helper()
	full := filepath.Join(ws, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("建目录失败 %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("写文件失败 %s: %v", rel, err)
	}
	return full
}

// assertExists 断言路径存在且内容匹配(内容传空串表示只查存在)
func assertExists(t *testing.T, ws, rel, want string) {
	t.Helper()
	full := filepath.Join(ws, filepath.FromSlash(rel))
	data, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("回退后 %s 不该消失: %v", rel, err)
	}
	if want != "" && string(data) != want {
		t.Fatalf("回退后 %s = %q, want %q", rel, string(data), want)
	}
}

func assertAbsent(t *testing.T, ws, rel string) {
	t.Helper()
	full := filepath.Join(ws, filepath.FromSlash(rel))
	if _, err := os.Stat(full); err == nil {
		t.Fatalf("回退后 %s 应被删除(目标版本里没有它)", rel)
	}
}

// 回退只改已跟踪的版本差异,未跟踪/被忽略文件(含 .gitignore 本身)原样保留
func TestRevertWorkspaceCodeKeepsUntrackedFiles(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-revert-untracked"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}

	// 一个真实项目工作区的典型样子:源码 + 忽略口径 + 被忽略的产物/密钥 + 用户自己的笔记
	writeWSFile(t, ws, "a.txt", "v1")
	writeWSFile(t, ws, ".gitignore", "node_modules/\ndist/\n.env\n")
	writeWSFile(t, ws, "notes/todo.md", "用户手工笔记")
	writeWSFile(t, ws, "node_modules/lib/index.js", "// dep")
	writeWSFile(t, ws, "dist/bundle.js", "// built")
	writeWSFile(t, ws, ".env", "SECRET=1")

	r1 := a.CommitWorkspace(conv, "第一次", "", json.RawMessage(`[]`))
	if !r1.Committed {
		t.Fatalf("首次提交失败: %+v", r1)
	}
	writeWSFile(t, ws, "a.txt", "v2")
	writeWSFile(t, ws, "b.txt", "只存在于第二个版本")
	if r2 := a.CommitWorkspace(conv, "第二次", "", json.RawMessage(`[]`)); !r2.Committed {
		t.Fatalf("第二次提交失败: %+v", r2)
	}

	rv := a.RevertWorkspaceCode(conv, r1.Hash)
	if !rv.Ok {
		t.Fatalf("回退失败: %+v", rv)
	}
	// 版本差异照常回退
	assertExists(t, ws, "a.txt", "v1")
	assertAbsent(t, ws, "b.txt") // 已跟踪文件在目标版本里没有 → 删除(正常回退语义)
	// 未跟踪/被忽略的一律不动
	assertExists(t, ws, "node_modules/lib/index.js", "// dep")
	assertExists(t, ws, "dist/bundle.js", "// built")
	assertExists(t, ws, ".env", "SECRET=1")
	assertExists(t, ws, ".gitignore", "node_modules/\ndist/\n.env\n")
	assertExists(t, ws, "notes/todo.md", "用户手工笔记")
	if rv.SafeRef == "" {
		t.Fatal("回退必须留下安全引用,否则用户无法反悔")
	}
}

// .gitignore 是「版本管理的输入」:目标版本里没有它时也不许被回退删除
func TestRevertWorkspaceCodeKeepsGitignore(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-revert-gitignore"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}

	// 第一个版本还没有 .gitignore(它随后才被用户加上并提交)
	writeWSFile(t, ws, "a.txt", "v1")
	r1 := a.CommitWorkspace(conv, "第一次", "", json.RawMessage(`[]`))
	if !r1.Committed {
		t.Fatalf("首次提交失败: %+v", r1)
	}
	writeWSFile(t, ws, ".gitignore", "node_modules/\n")
	writeWSFile(t, ws, "a.txt", "v2")
	if r := a.CommitWorkspace(conv, "第二次", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("第二次提交失败: %+v", r)
	}

	if rv := a.RevertWorkspaceCode(conv, r1.Hash); !rv.Ok {
		t.Fatalf("回退失败: %+v", rv)
	}
	assertExists(t, ws, "a.txt", "v1")
	assertExists(t, ws, ".gitignore", "node_modules/\n")
}

// 回退后版本指针落在目标提交上,且索引与工作区一致(下一次提交能正常延续)
func TestRevertWorkspaceCodeMovesHead(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-revert-head"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	writeWSFile(t, ws, "a.txt", "v1")
	r1 := a.CommitWorkspace(conv, "第一次", "", json.RawMessage(`[]`))
	if !r1.Committed {
		t.Fatalf("首次提交失败: %+v", r1)
	}
	writeWSFile(t, ws, "a.txt", "v2")
	r2 := a.CommitWorkspace(conv, "第二次", "", json.RawMessage(`[]`))
	if !r2.Committed {
		t.Fatalf("第二次提交失败: %+v", r2)
	}
	if rv := a.RevertWorkspaceCode(conv, r1.Hash); !rv.Ok || rv.Hash != r1.Hash {
		t.Fatalf("回退失败: %+v", rv)
	}

	// 回退后再改同一文件:必须产生新提交(索引没被落下的旧条目卡住)
	writeWSFile(t, ws, "a.txt", "v3")
	r3 := a.CommitWorkspace(conv, "回退后继续", "", json.RawMessage(`[]`))
	if !r3.Committed {
		t.Fatalf("回退后继续提交失败: %+v", r3)
	}
	if data, err := os.ReadFile(filepath.Join(ws, "a.txt")); err != nil || string(data) != "v3" {
		t.Fatalf("回退后继续工作异常: %q err=%v", string(data), err)
	}
}
