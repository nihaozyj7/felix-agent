package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

/* ================= 逐个 Add 不再走全量 Status(风扇狂转的根因) =================
 *
 * go-git 的 Worktree.Add 会无条件先算一次全量 Status(遍历工作区 + 读每个未忽略
 * 文件算哈希),只有 AddWithOptions{SkipStatus:true} 能绕开。候选有 N 个文件时
 * 就是 N 次全量扫描 —— 候选集本身已经用同一套忽略规则筛过了,再查一遍纯属浪费,
 * 实测正是「对话一结束风扇狂转几十秒」的来源(见 perf 的 msAdd 分段)。
 *
 * SkipStatus 的代价是它无视忽略规则,所以调用方必须保证传进来的都是合法候选路径:
 * 本测试守住这条契约 —— 被内置清单 / 工作区 .gitignore 拦掉的路径一律不进索引。
 */

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// indexNames 索引里的全部路径
func indexNames(t *testing.T, ws, gitDir string) map[string]bool {
	t.Helper()
	repo, err := openWorkspaceRepo(ws, gitDir)
	if err != nil {
		t.Fatalf("打开仓库失败: %v", err)
	}
	idx, err := repo.Storer.Index()
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]bool, len(idx.Entries))
	for _, e := range idx.Entries {
		out[e.Name] = true
	}
	return out
}

func TestCommitWorkspaceAddSkipsStatus(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-skipstatus"
	a.CreateWorkspace(conv)
	ws := testWorkspacePath(conv)

	mustWrite(t, filepath.Join(ws, "a.txt"), "ok")
	mustWrite(t, filepath.Join(ws, "node_modules", "pkg", "index.js"), "x")
	mustWrite(t, filepath.Join(ws, "sub", "dist", "bundle.js"), "y")
	mustWrite(t, filepath.Join(ws, ".gitignore"), "secret/\n")
	mustWrite(t, filepath.Join(ws, "secret", "key.txt"), "z")

	// 四条都走精确路径分支(takeDirty),其中三条必须被忽略规则拦下
	for _, p := range []string{
		"a.txt",
		"node_modules/pkg/index.js",
		"sub/dist/bundle.js",
		"secret/key.txt",
	} {
		noteDirtyPath(conv, p)
	}

	res := a.CommitWorkspace(conv, "跳过状态检查", "摘要", json.RawMessage(`[]`))
	if !res.Committed || res.Hash == "" {
		t.Fatalf("普通文件应正常提交: %+v", res)
	}

	gitDir, err := gitDirFor(conv)
	if err != nil {
		t.Fatal(err)
	}
	names := indexNames(t, ws, gitDir)
	if !names["a.txt"] {
		t.Error("a.txt 应在索引里")
	}
	for _, bad := range []string{
		"node_modules/pkg/index.js", // 内置清单
		"sub/dist/bundle.js",        // 内置清单(dist 任意层级)
		"secret/key.txt",            // 工作区 .gitignore
	} {
		if names[bad] {
			t.Errorf("SkipStatus 不做忽略检查,调用方必须过滤:%s 不该进索引", bad)
		}
	}
}

// TestShadowIgnoredPathMatchesWalk 单元:逐条判定的口径必须与 commitCandidates 的 walk
// 完全一致 —— 两处任何一处漂移,都会出现「候选集没筛掉、SkipStatus 又不查」的漏网文件。
func TestShadowIgnoredPathMatchesWalk(t *testing.T) {
	ws := t.TempDir()
	mustWrite(t, filepath.Join(ws, ".gitignore"), "secret/\n")
	mustWrite(t, filepath.Join(ws, "sub", ".gitignore"), "*.tmp\n")
	for _, p := range []string{
		"README.md",
		"a.tmp",
		"node_modules/pkg/index.js",
		"build/bin/app.exe",
		"secret/key.txt",
		"sub/a.tmp",
		"sub/b.txt",
	} {
		mustWrite(t, filepath.Join(ws, filepath.FromSlash(p)), "x")
	}

	walked := map[string]bool{}
	newWorkspaceIgnore(ws, shadowRepoExcludes()).walk(ws, nil, func(rel string, _ os.FileInfo) {
		walked[rel] = true
	})

	for _, p := range []string{
		"README.md",
		"a.tmp",
		"node_modules/pkg/index.js",
		"build/bin/app.exe",
		"secret/key.txt",
		"sub/a.tmp",
		"sub/b.txt",
	} {
		ignored := !walked[p]
		if got := shadowIgnoredPath(ws, p); got != ignored {
			t.Errorf("%s: 逐条判定=%v,walk 判定=%v,两处口径必须一致", p, got, ignored)
		}
	}
}
