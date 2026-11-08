package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/object"
)

/* ================= 依赖/可重建缓存目录不进影子仓库 =================
 *
 * 2026 年性能审查:含 node_modules 的工作区(3000 文件)首次提交 6.5s、
 * 无改动的空提交 1.5s——对话结束每次都调用 CommitWorkspace,代价直接落在收尾时刻,
 * 且这些内容会被全量复制进 %AppData%\Felix\git。既然包管理器随时可重建,
 * 它们就不该进回退历史(见 git.go 的 vcsSkippedDirs)。
 */

// headTreePaths 返回指定对话 HEAD 提交里的全部文件路径(递归,含子目录)。
func headTreePaths(t *testing.T, conv string) []string {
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
	var paths []string
	if err := tree.Files().ForEach(func(f *object.File) error {
		paths = append(paths, f.Name)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return paths
}

func hasPrefixPath(paths []string, prefix string) bool {
	for _, p := range paths {
		if len(p) >= len(prefix) && p[:len(prefix)] == prefix {
			return true
		}
	}
	return false
}

// 依赖缓存目录不进提交,普通代码与产物目录照常提交。
func TestCommitWorkspaceSkipsReconstructedDirs(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-vcs-skip"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	files := map[string]string{
		"src/main.go":                  "package main\n",
		"dist/index.html":              "<html></html>\n", // 可能是用户成果,必须照常提交
		"node_modules/react/index.js":  "module.exports=1\n",
		"pkg/node_modules/x/index.js":  "module.exports=2\n", // 子目录里的依赖目录同样排除
		"__pycache__/mod.cpython.pyc":  "binary\n",
		".venv/lib/site.py":            "print(1)\n",
		"target/debug/deps/librs.rlib": "binary\n",
	}
	for rel, body := range files {
		p := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("首次提交应成功: %+v", r)
	}

	paths := headTreePaths(t, conv)
	for _, want := range []string{"src/main.go", "dist/index.html"} {
		found := false
		for _, p := range paths {
			if p == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s 应被提交,实际提交内容: %v", want, paths)
		}
	}
	for _, skip := range []string{"node_modules/", "pkg/node_modules/", "__pycache__/", ".venv/", "target/"} {
		if hasPrefixPath(paths, skip) {
			t.Fatalf("%s 下的文件不应进版本历史,实际: %v", skip, paths)
		}
	}
	// 被排除目录里的文件必须原样留在工作区(只是不提交,不是删除)
	for rel := range files {
		if _, err := os.Stat(filepath.Join(ws, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("工作区文件不应被动过: %s err=%v", rel, err)
		}
	}
}

// 只改依赖目录里的文件不产生提交(避免纯依赖变动污染回退历史)。
func TestCommitWorkspaceIgnoresChangesInSkippedDirs(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-vcs-skip-only"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r1 := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if !r1.Committed {
		t.Fatalf("首次提交应成功: %+v", r1)
	}
	dep := filepath.Join(ws, "node_modules", "pkg")
	if err := os.MkdirAll(dep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dep, "index.js"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r2 := a.CommitWorkspace(conv, "只动依赖", "", json.RawMessage(`[]`))
	if r2.Committed {
		t.Fatalf("只改依赖目录不应产生提交: %+v", r2)
	}
	if r2.Hash != r1.Hash {
		t.Fatalf("无提交时应返回当前 HEAD: got %q want %q", r2.Hash, r1.Hash)
	}
}
