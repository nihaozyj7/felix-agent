package main

import (
	"os"
	"path/filepath"
	"testing"
)

/* ================= 输入区 @ 引用的工作区文件清单 ================= */

// mkWorkspaceFiles 在目录下批量造文件(路径用 / 分隔,自动建父目录)
func mkWorkspaceFiles(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// hasRel 判断清单里是否有某个条目(目录按带尾 / 的形式)
func hasRel(list WorkspaceFileList, rel string) bool {
	for _, e := range list.Entries {
		if e.Rel == rel {
			return true
		}
	}
	return false
}

func TestListWorkspaceFiles(t *testing.T) {
	cases := []struct {
		name     string
		build    func(t *testing.T, ws string)
		want     []string // 必须在结果里出现的条目
		absent   []string // 必须不出现的条目
		truncate bool
	}{
		{
			name: "普通文件与目录",
			build: func(t *testing.T, ws string) {
				mkWorkspaceFiles(t, ws, "a.go", "src/b.ts", "docs/c.md")
			},
			want: []string{"a.go", "src/", "src/b.ts", "docs/", "docs/c.md"},
		},
		{
			name: "忽略 git 内部、依赖目录与对话快照",
			build: func(t *testing.T, ws string) {
				mkWorkspaceFiles(t, ws, ".git/config", "node_modules/pkg/index.js", "main.go", convSnapshotFile)
			},
			want:   []string{"main.go"},
			absent: []string{".git/", ".git/config", "node_modules/", "node_modules/pkg/index.js", convSnapshotFile},
		},
		{
			name: "遵守工作区根 .gitignore",
			build: func(t *testing.T, ws string) {
				if err := os.WriteFile(filepath.Join(ws, ".gitignore"), []byte("build/\n*.log\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				mkWorkspaceFiles(t, ws, "build/out.bin", "run.log", "keep.txt")
			},
			want:   []string{".gitignore", "keep.txt"},
			absent: []string{"build/", "build/out.bin", "run.log"},
		},
		{
			// 记忆文件对 @ 与对模型一样可见,不当私有数据藏起来
			name: "记忆文件可见",
			build: func(t *testing.T, ws string) {
				mkWorkspaceFiles(t, ws, agentsFile, memoryFile)
			},
			want: []string{agentsFile, memoryFile},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			isolateAppData(t)
			a := newTestApp(t)
			conv := "conv-ws-files"
			ws := a.CreateWorkspace(conv)
			if ws == "" {
				t.Fatal("创建工作区失败")
			}
			c.build(t, ws)
			list := a.ListWorkspaceFiles(conv)
			if list.Error != "" {
				t.Fatalf("不应报错: %s", list.Error)
			}
			if list.Root != ws {
				t.Fatalf("Root 应为 %s,实得 %s", ws, list.Root)
			}
			for _, rel := range c.want {
				if !hasRel(list, rel) {
					t.Fatalf("结果缺 %q,实得 %+v", rel, list.Entries)
				}
			}
			for _, rel := range c.absent {
				if hasRel(list, rel) {
					t.Fatalf("结果不应有 %q,实得 %+v", rel, list.Entries)
				}
			}
		})
	}
}

// 目录条目带尾 /、文件不带(isDir 与前端展示一致)
func TestListWorkspaceFilesDirMarker(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-ws-marker"
	ws := a.CreateWorkspace(conv)
	mkWorkspaceFiles(t, ws, "sub/x.txt")
	list := a.ListWorkspaceFiles(conv)
	found := false
	for _, e := range list.Entries {
		if e.Rel == "sub/" {
			found = true
			if !e.IsDir {
				t.Fatal("sub/ 应标记为目录")
			}
		}
		if e.Rel == "sub/x.txt" && e.IsDir {
			t.Fatal("文件不应标记为目录")
		}
	}
	if !found {
		t.Fatalf("缺少目录条目,实得 %+v", list.Entries)
	}
}

// 无对话 / 非法 id 时给 Error 而不是静默空列表
func TestListWorkspaceFilesNoWorkspace(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	if list := a.ListWorkspaceFiles(""); list.Error == "" || len(list.Entries) != 0 {
		t.Fatalf("空对话 id 应报错且无条目,实得 %+v", list)
	}
}

// 条目数触顶时置 truncated,且总数不超上限
func TestListWorkspaceFilesTruncated(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-ws-trunc"
	ws := a.CreateWorkspace(conv)
	files := make([]string, 0, workspaceFileListLimit+20)
	for i := 0; i < workspaceFileListLimit+20; i++ {
		files = append(files, "f"+itoa(i)+".txt")
	}
	mkWorkspaceFiles(t, ws, files...)
	list := a.ListWorkspaceFiles(conv)
	if !list.Truncated {
		t.Fatalf("应标记 truncated,实得 %d 条", len(list.Entries))
	}
	if len(list.Entries) > workspaceFileListLimit {
		t.Fatalf("条目数超上限: %d", len(list.Entries))
	}
}
