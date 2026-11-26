package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

/* ================= 内置默认忽略清单 ================= */

// 没有任何 .gitignore 的工作区里(对话工作区的常态),内置清单命中的依赖/构建产物目录
// 与嵌套 .git 不进版本历史,源码照常提交。
func TestCommitWorkspaceBuiltinExcludes(t *testing.T) {
	isolateAppData(t)
	isolateUserGitConfig(t)
	a := newTestApp(t)
	conv := "conv-builtin-excludes"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	writeWorkspaceFiles(t, ws, map[string]string{
		"src/main.go":               "package main\n",
		"notes.md":                  "n\n",
		"node_modules/lib/index.js": "module.exports=1\n",
		"pkg/node_modules/x.js":     "module.exports=2\n",
		"dist/out.js":               "// out\n",
		"build/out.o":               "obj\n",
		"target/out":                "bin\n",
		"vendor/lib.go":             "package lib\n",
		"__pycache__/mod.pyc":       "bin\n",
		".venv/lib/site.py":         "print(2)\n",
		"pkg/.git/HEAD":             "ref: refs/heads/main\n",
	})

	r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if !r.Committed {
		t.Fatalf("首次提交应成功: %+v", r)
	}
	paths := headTreePaths(t, conv)
	for _, want := range []string{"src/main.go", "notes.md"} {
		if !pathInList(paths, want) {
			t.Fatalf("%s 应被提交,实际: %v", want, paths)
		}
	}
	for _, skip := range []string{"node_modules/", "pkg/node_modules/", "dist/", "build/", "target/", "vendor/", "__pycache__/", ".venv/", "pkg/.git/"} {
		if hasPrefixPath(paths, skip) {
			t.Fatalf("%s 命中内置忽略清单,不应进历史,实际: %v", skip, paths)
		}
	}
	// 被忽略目录里的文件必须原样留在工作区(只是不提交,不是删除)
	for _, rel := range []string{"node_modules/lib/index.js", "pkg/.git/HEAD", "vendor/lib.go"} {
		if _, err := os.Stat(filepath.Join(ws, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("工作区文件不应被动过: %s err=%v", rel, err)
		}
	}
}

// 内置清单是最低优先级:工作区 .gitignore 的 ! 规则可以找回任意一项,
// 没写 ! 的照旧忽略。
func TestBuiltinExcludesOverridable(t *testing.T) {
	isolateAppData(t)
	isolateUserGitConfig(t)
	a := newTestApp(t)
	conv := "conv-builtin-override"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	writeWorkspaceFiles(t, ws, map[string]string{
		"src/main.go":   "package main\n",
		"vendor/lib.go": "package lib\n",
		"dist/out.js":   "// out\n",
	})
	if err := os.WriteFile(filepath.Join(ws, ".gitignore"), []byte("!vendor/\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if !r.Committed {
		t.Fatalf("首次提交应成功: %+v", r)
	}
	paths := headTreePaths(t, conv)
	for _, want := range []string{".gitignore", "src/main.go", "vendor/lib.go"} {
		if !pathInList(paths, want) {
			t.Fatalf("%s 应被提交(被 ! 规则找回),实际: %v", want, paths)
		}
	}
	if hasPrefixPath(paths, "dist/") {
		t.Fatalf("dist/ 未被找回,仍应忽略,实际: %v", paths)
	}
}

// 内置清单生效前就已入库的历史遗留(如 node_modules、嵌套 .git)由摘除逻辑清出索引,
// 之后的新提交不再包含它们;磁盘文件不动。
func TestCommitWorkspaceDropsTrackedIgnored(t *testing.T) {
	isolateAppData(t)
	isolateUserGitConfig(t)
	a := newTestApp(t)
	conv := "conv-drop-ignored"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	writeWorkspaceFiles(t, ws, map[string]string{
		"src/main.go":               "package main\n",
		"node_modules/lib/index.js": "module.exports=1\n",
		"pkg/.git/HEAD":             "ref: refs/heads/main\n",
	})
	// 旧行为全量 add,把依赖目录与嵌套 .git 一起入库,模拟存量老仓库
	legacyCommit(t, conv, "历史遗留")

	// 触发一次有实质改动的正常提交
	writeWorkspaceFiles(t, ws, map[string]string{"src/main.go": "package main // v2\n"})
	r := a.CommitWorkspace(conv, "二次", "", json.RawMessage(`[]`))
	if !r.Committed {
		t.Fatalf("二次提交应成功: %+v", r)
	}
	paths := headTreePaths(t, conv)
	if !pathInList(paths, "src/main.go") {
		t.Fatalf("src/main.go 应被提交,实际: %v", paths)
	}
	for _, skip := range []string{"node_modules/", "pkg/.git/"} {
		if hasPrefixPath(paths, skip) {
			t.Fatalf("历史遗留 %s 应被摘除出版本历史,实际: %v", skip, paths)
		}
	}
	// 磁盘文件不动
	if _, err := os.Stat(filepath.Join(ws, "node_modules", "lib", "index.js")); err != nil {
		t.Fatalf("工作区文件不应被动过: %v", err)
	}
}
