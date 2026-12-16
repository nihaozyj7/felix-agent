package main

import (
	"os"
	"path/filepath"
	"testing"
)

// writeFiles 在目录下按「相对路径 → 内容」写入文件(自动建父目录)
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// 临时对话「原地重命名」:文件夹搬进 Felix 持久目录 %AppData%\Felix\projects\<新名字>,
// 内容原样保留、登记改到新路径,并且此后不再是「临时对话」(删除对话不再连带删文件夹)。
func TestPromoteWorkspaceInPlace(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-promote-in"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("创建工作区失败")
	}
	writeFiles(t, ws, map[string]string{"a.txt": "hello", "sub/b.txt": "nested"})

	res := a.PromoteWorkspace(conv, "我的项目", "")
	if res.Error != "" || res.Path == "" {
		t.Fatalf("原地重命名失败: %+v", res)
	}
	root, err := workspaceRoot()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(filepath.Dir(root), "projects", "我的项目")
	if res.Path != want {
		t.Fatalf("新路径 = %q, want %q", res.Path, want)
	}
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Fatalf("旧目录仍在: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(want, "a.txt")); err != nil || string(data) != "hello" {
		t.Fatalf("文件未随目录搬走: %q err=%v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(want, "sub", "b.txt")); err != nil || string(data) != "nested" {
		t.Fatalf("子目录文件未搬走: %q err=%v", string(data), err)
	}
	if got := a.RegisteredWorkspaces()[conv]; got != want {
		t.Fatalf("登记路径 = %q, want %q", got, want)
	}
	// 已不是临时工作区:不再是「内置工作区」(删除对话不会连带删文件夹)
	if imp := a.InspectWorkspaceForDelete(conv); imp.Managed {
		t.Fatalf("原地重命名后不应再判定为内置工作区: %+v", imp)
	}
	deleteWorkspaceNow(conv)
	if _, err := os.Stat(filepath.Join(want, "a.txt")); err != nil {
		t.Fatalf("永久对话的工作区被删除连带删掉了: %v", err)
	}
}

// 「移动并重命名」:工作区搬到用户选择的目录下,内容与登记一并跟随。
func TestPromoteWorkspaceMove(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-promote-mv"
	ws := a.CreateWorkspace(conv)
	writeFiles(t, ws, map[string]string{"doc.md": "内容"})
	dest := t.TempDir()

	res := a.PromoteWorkspace(conv, "搬走的项目", dest)
	want := filepath.Join(dest, "搬走的项目")
	if res.Error != "" || res.Path != want {
		t.Fatalf("移动并重命名失败: %+v (want %q)", res, want)
	}
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Fatalf("旧目录仍在: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(want, "doc.md")); err != nil || string(data) != "内容" {
		t.Fatalf("文件未搬走: %q err=%v", string(data), err)
	}
	if got := a.RegisteredWorkspaces()[conv]; got != want {
		t.Fatalf("登记路径 = %q, want %q", got, want)
	}
	// 目标不在 workspace 根下 → 删除对话只移除登记,绝不删用户目录
	deleteWorkspaceNow(conv)
	if _, err := os.Stat(filepath.Join(want, "doc.md")); err != nil {
		t.Fatalf("搬到用户目录的工作区被删: %v", err)
	}
}

// 共享同一临时工作区的对话:转换后登记一并跟随,不会有人还指着旧路径。
func TestPromoteWorkspaceUpdatesSharedRegistrations(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	ws := a.CreateWorkspace("conv-share-a")
	if got := a.ReuseWorkspace("conv-share-b", "conv-share-a"); got != ws {
		t.Fatalf("ReuseWorkspace = %q, want %q", got, ws)
	}
	res := a.PromoteWorkspace("conv-share-a", "共享项目", "")
	if res.Error != "" {
		t.Fatalf("转换失败: %+v", res)
	}
	reg := a.RegisteredWorkspaces()
	if reg["conv-share-a"] != res.Path || reg["conv-share-b"] != res.Path {
		t.Fatalf("共享同一工作区的登记未一并改写: %v", reg)
	}
}

// 非法调用一律返回错误,不能动到任何目录。
func TestPromoteWorkspaceErrors(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-promote-err"
	ws := a.CreateWorkspace(conv)

	// 空名字
	if r := a.PromoteWorkspace(conv, "   ", ""); r.Error == "" {
		t.Fatal("空名字被接受")
	}
	// 非法 convId
	if r := a.PromoteWorkspace("../evil", "x", ""); r.Error == "" {
		t.Fatal("非法 convId 被接受")
	}
	// 未登记(无工作区)的对话
	if r := a.PromoteWorkspace("conv-no-such", "x", ""); r.Error == "" {
		t.Fatal("无工作区的对话被接受")
	}
	// 目标已存在(持久目录下已有同名文件夹)
	perm, err := permanentWorkspaceRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(perm, "已存在"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := a.PromoteWorkspace(conv, "已存在", ""); r.Error == "" {
		t.Fatal("目标已存在时被接受")
	}
	// 目标目录不存在
	if r := a.PromoteWorkspace(conv, "新名", filepath.Join(t.TempDir(), "no-such-dir")); r.Error == "" {
		t.Fatal("目标目录不存在时被接受")
	}
	// 目标落在临时工作区根下(会被当成临时对话,连同删除对话被连带删除)
	root, err := workspaceRoot()
	if err != nil {
		t.Fatal(err)
	}
	underRoot := filepath.Join(root, "sub-dir")
	if err := os.MkdirAll(underRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if r := a.PromoteWorkspace(conv, "新名", underRoot); r.Error == "" {
		t.Fatal("目标在临时工作区根下时被接受")
	}
	// 上面全部失败后,原工作区与登记必须原封不动
	if got := a.RegisteredWorkspaces()[conv]; got != ws {
		t.Fatalf("失败的调用改动了登记: %q", got)
	}
	if st, err := os.Stat(ws); err != nil || !st.IsDir() {
		t.Fatalf("失败的调用动到了工作区: %v", err)
	}
	// 转换成功后再次转换:已不是临时对话,拒绝
	if r := a.PromoteWorkspace(conv, "永久项目", ""); r.Error != "" {
		t.Fatalf("首次转换失败: %+v", r)
	}
	if r := a.PromoteWorkspace(conv, "再转一次", ""); r.Error == "" {
		t.Fatal("已转换的对话被再次转换")
	}
	// 用户自己打开的文件夹也不是临时对话
	ext := t.TempDir()
	idx, err := loadWorkspaceIndex()
	if err != nil {
		t.Fatal(err)
	}
	if err := idx.set("conv-ext-promote", ext); err != nil {
		t.Fatal(err)
	}
	if r := a.PromoteWorkspace("conv-ext-promote", "x", ""); r.Error == "" {
		t.Fatal("用户打开的项目文件夹被当成临时对话转换")
	}
}

// 名字里的非法字符会被清洗成合法目录名。
func TestPromoteWorkspaceSanitizesName(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-promote-san"
	a.CreateWorkspace(conv)
	res := a.PromoteWorkspace(conv, `a/b:c*d`, "")
	if res.Error != "" {
		t.Fatalf("转换失败: %+v", res)
	}
	if got := filepath.Base(res.Path); got != "a_b_c_d" {
		t.Fatalf("清洗后的目录名 = %q, want %q", got, "a_b_c_d")
	}
}

// copyDirTree:整棵树原样复制(跨卷搬迁的兜底路径)。
func TestCopyDirTree(t *testing.T) {
	src := t.TempDir()
	writeFiles(t, src, map[string]string{"a.txt": "A", "sub/b.txt": "B"})
	dst := filepath.Join(t.TempDir(), "copy")
	if err := copyDirTree(src, dst); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{"a.txt": "A", "sub/b.txt": "B"} {
		data, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
		if err != nil || string(data) != want {
			t.Fatalf("%s 复制不符: %q err=%v", rel, string(data), err)
		}
	}
}
