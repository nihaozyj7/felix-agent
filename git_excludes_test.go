package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
	"github.com/go-git/go-git/v5/plumbing/object"
)

/* ================= 影子仓库的忽略规则 =================
 *
 * 内置默认清单兜底 + 用户配置可覆盖(见 git.go 的 builtinExcludeNames / userExcludePatterns):
 *   1) 内置默认清单(node_modules 等常见依赖/构建产物目录,最低优先级,可被 ! 规则找回);
 *   2) 工作区 .gitignore;
 *   3) 用户级排除文件 core.excludesFile(缺省 $XDG_CONFIG_HOME/git/ignore)。
 * 本文件的测试用自定义目录名(不与内置清单重名)单独验证 2)、3) 的增量行为,
 * 内置清单本身见 git_builtin_ignore_test.go。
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

func pathInList(paths []string, want string) bool {
	for _, p := range paths {
		if p == want {
			return true
		}
	}
	return false
}

// writeWorkspaceFiles 在工作区里按相对路径批量写文件
func writeWorkspaceFiles(t *testing.T, ws string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// isolateUserGitConfig 把用户目录相关的环境变量指到临时目录,
// 让测试里的 core.excludesFile 与默认 ignore 文件完全可控。
func isolateUserGitConfig(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	return home
}

// 工作区 .gitignore 生效:排除目录不进历史,未被规则覆盖的目录照常提交
// (夹具用不与内置清单重名的自定义目录,单独验证 .gitignore 的增量行为)。
func TestCommitWorkspaceRespectsWorkspaceGitignore(t *testing.T) {
	isolateAppData(t)
	isolateUserGitConfig(t)
	a := newTestApp(t)
	conv := "conv-gitignore"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	files := map[string]string{
		"src/main.go":         "package main\n",
		"assets/data.bin":     "binary\n", // 没有被 .gitignore 覆盖 → 照常提交
		"local-libs/a.js":     "module.exports=1\n",
		"pkg/local-libs/b.js": "module.exports=2\n", // 子目录里的排除目录同样按 .gitignore 排除
		"run.log":             "log\n",
	}
	writeWorkspaceFiles(t, ws, files)
	if err := os.WriteFile(filepath.Join(ws, ".gitignore"), []byte("local-libs/\n*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("首次提交应成功: %+v", r)
	}

	paths := headTreePaths(t, conv)
	for _, want := range []string{"src/main.go", "assets/data.bin", ".gitignore"} {
		if !pathInList(paths, want) {
			t.Fatalf("%s 应被提交,实际提交内容: %v", want, paths)
		}
	}
	for _, skip := range []string{"local-libs/", "pkg/local-libs/"} {
		if hasPrefixPath(paths, skip) {
			t.Fatalf("%s 被 .gitignore 排除,不应进历史,实际: %v", skip, paths)
		}
	}
	if pathInList(paths, "run.log") {
		t.Fatalf("run.log 命中 *.log,不应进历史,实际: %v", paths)
	}
	// 被排除目录里的文件必须原样留在工作区(只是不提交,不是删除)
	for rel := range files {
		if _, err := os.Stat(filepath.Join(ws, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("工作区文件不应被动过: %s err=%v", rel, err)
		}
	}
}

// 用户级排除文件(core.excludesFile 缺省位置)生效;只改被排除目录不产生提交。
func TestCommitWorkspaceRespectsUserExcludeFile(t *testing.T) {
	isolateAppData(t)
	home := isolateUserGitConfig(t)
	ignorePath := filepath.Join(home, "git", "ignore")
	if err := os.MkdirAll(filepath.Dir(ignorePath), 0o755); err != nil {
		t.Fatal(err)
	}
	ignoreBody := "# 用户级排除\nlocal-lib/\n\n.scratch/\n"
	if err := os.WriteFile(ignorePath, []byte(ignoreBody), 0o644); err != nil {
		t.Fatal(err)
	}

	a := newTestApp(t)
	conv := "conv-user-excludes"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	writeWorkspaceFiles(t, ws, map[string]string{
		"src/app.py":           "print(1)\n",
		"local-lib/lib/a.js":   "module.exports=1\n",
		".scratch/lib/site.py": "print(2)\n",
		"assets/index.html":    "<html></html>\n",
	})

	r1 := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`))
	if !r1.Committed {
		t.Fatalf("首次提交应成功: %+v", r1)
	}
	paths := headTreePaths(t, conv)
	for _, want := range []string{"src/app.py", "assets/index.html"} {
		if !pathInList(paths, want) {
			t.Fatalf("%s 应被提交,实际: %v", want, paths)
		}
	}
	for _, skip := range []string{"local-lib/", ".scratch/"} {
		if hasPrefixPath(paths, skip) {
			t.Fatalf("%s 被用户级排除文件排除,不应进历史,实际: %v", skip, paths)
		}
	}

	// 只改被排除目录 → 无实质改动,不产生提交
	writeWorkspaceFiles(t, ws, map[string]string{"local-lib/lib/a.js": "module.exports=2\n"})
	r2 := a.CommitWorkspace(conv, "只动依赖", "", json.RawMessage(`[]`))
	if r2.Committed {
		t.Fatalf("只改被排除目录不应产生提交: %+v", r2)
	}
	if r2.Hash != r1.Hash {
		t.Fatalf("无提交时应返回当前 HEAD: got %q want %q", r2.Hash, r1.Hash)
	}
}

// core.excludesFile 指向自定义路径时按该文件解析(相对仓库根,支持注释与空行)。
func TestCommitWorkspaceRespectsCoreExcludesFile(t *testing.T) {
	isolateAppData(t)
	home := isolateUserGitConfig(t)
	custom := filepath.Join(home, "my-ignore")
	if err := os.WriteFile(custom, []byte("# 自选规则\n*.log\nartifacts/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitconfig := "[core]\n\texcludesFile = " + filepath.ToSlash(custom) + "\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(gitconfig), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := configExcludesFile(); filepath.Clean(got) != filepath.Clean(custom) {
		t.Fatalf("core.excludesFile 解析错误: got %q want %q", got, custom)
	}

	a := newTestApp(t)
	conv := "conv-core-excludes"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	writeWorkspaceFiles(t, ws, map[string]string{
		"src/main.go":        "package main\n",
		"debug.log":          "log\n",
		"artifacts/out.json": "{}\n", // 用户在 core.excludesFile 里排除了 artifacts/,程序照做
	})
	if r := a.CommitWorkspace(conv, "首次", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("首次提交应成功: %+v", r)
	}
	paths := headTreePaths(t, conv)
	if !pathInList(paths, "src/main.go") {
		t.Fatalf("src/main.go 应被提交,实际: %v", paths)
	}
	if pathInList(paths, "debug.log") || hasPrefixPath(paths, "artifacts/") {
		t.Fatalf("core.excludesFile 里的规则应生效,实际: %v", paths)
	}
}

// 排除文件被修改后规则立即生效(缓存按 mtime+size 失效)。
func TestUserExcludePatternsCacheInvalidation(t *testing.T) {
	home := isolateUserGitConfig(t)
	ignorePath := filepath.Join(home, "git", "ignore")
	if err := os.MkdirAll(filepath.Dir(ignorePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ignorePath, []byte("node_modules/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := userExcludePatterns()
	if !gitignore.NewMatcher(first).Match([]string{"node_modules"}, true) {
		t.Fatal("首次读取应包含 node_modules 规则")
	}
	if gitignore.NewMatcher(first).Match([]string{"dist"}, true) {
		t.Fatal("首次读取不应匹配 dist")
	}

	// 内容长度不同 + 重写,保证 mtime/size 至少一项变化
	if err := os.WriteFile(ignorePath, []byte("node_modules/\ndist/\n.venv/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := userExcludePatterns()
	m := gitignore.NewMatcher(second)
	if !m.Match([]string{"dist"}, true) {
		t.Fatal("排除文件改动后应重新加载(缓存未失效)")
	}
	if !m.Match([]string{".venv"}, true) {
		t.Fatal("新增规则未生效")
	}
}

// 解析细节:跳过注释与空行,保留 ! 反转与目录模式语义。
func TestReadExcludeFileParsesGitignoreSyntax(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ignore")
	body := "# 注释行\n\n  \nnode_modules/\n*.log\n!keep.log\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	pats := readExcludeFile(path)
	if len(pats) != 3 {
		t.Fatalf("应只解析出 3 条规则(跳过注释/空行),实际 %d 条", len(pats))
	}
	m := gitignore.NewMatcher(pats)
	if !m.Match([]string{"node_modules"}, true) {
		t.Fatal("目录模式应匹配")
	}
	if !m.Match([]string{"node_modules", "a"}, false) {
		t.Fatal("目录模式应匹配子路径")
	}
	if m.Match([]string{"src", "main.go"}, false) {
		t.Fatal("不应误匹配普通文件")
	}
	if !m.Match([]string{"a.log"}, false) {
		t.Fatal("*.log 应匹配")
	}
	if m.Match([]string{"keep.log"}, false) {
		t.Fatal("! 反转规则应生效")
	}
}

// 文件不存在时退化为「没有用户级规则」,不影响记忆文件排除。
func TestUserExcludePatternsMissingFile(t *testing.T) {
	isolateUserGitConfig(t)
	if pats := userExcludePatterns(); len(pats) != 0 {
		t.Fatalf("无排除文件时应返回空规则,实际 %d 条", len(pats))
	}
	m := gitignore.NewMatcher(shadowRepoExcludes())
	if !m.Match([]string{agentsFile}, false) {
		t.Fatal("无论用户配置如何,记忆文件都必须被排除")
	}
}
