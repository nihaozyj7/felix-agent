package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 删除对话前的影响评估:内置工作区判定、文件/目录统计、共享判定。
func TestInspectWorkspaceForDelete(t *testing.T) {
	isolateAppData(t)
	a := &App{}

	// 未登记的对话:空评估
	if imp := a.InspectWorkspaceForDelete("conv-none"); imp.Path != "" || imp.Managed || imp.Files != 0 {
		t.Fatalf("未登记对话应返回空评估, got %+v", imp)
	}

	conv := "conv-inspect"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("创建工作区失败")
	}
	// 空工作区:是内置工作区,但没有内容
	imp := a.InspectWorkspaceForDelete(conv)
	if !imp.Managed || imp.Shared || imp.Files != 0 || imp.Dirs != 0 {
		t.Fatalf("空工作区评估不符, got %+v", imp)
	}

	// 写入两个文件 + 一个子目录
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(ws, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "b.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	imp = a.InspectWorkspaceForDelete(conv)
	if imp.Files != 2 || imp.Dirs != 1 || imp.Truncated {
		t.Fatalf("统计不符, got %+v", imp)
	}

	// 被其它对话复用:双方都应判定为共享(删除只移除登记,不动文件夹)
	if got := a.ReuseWorkspace("conv-inspect2", conv); got != ws {
		t.Fatalf("ReuseWorkspace = %q, want %q", got, ws)
	}
	if !a.InspectWorkspaceForDelete(conv).Shared || !a.InspectWorkspaceForDelete("conv-inspect2").Shared {
		t.Fatal("共享工作区应判定为 Shared")
	}

	// 外部打开的文件夹:不是内置工作区
	ext := t.TempDir()
	if err := os.WriteFile(filepath.Join(ext, "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := loadWorkspaceIndex()
	if err != nil {
		t.Fatal(err)
	}
	if err := idx.set("conv-ext", ext); err != nil {
		t.Fatal(err)
	}
	imp = a.InspectWorkspaceForDelete("conv-ext")
	if imp.Managed || imp.Path != ext || imp.Files != 1 {
		t.Fatalf("外部文件夹评估不符, got %+v", imp)
	}
}

// 统计条目超过上限时截断,避免巨大工作区在删除前长时间遍历。
func TestCountWorkspaceEntriesTruncated(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < workspaceScanLimit+5; i++ {
		if err := os.WriteFile(filepath.Join(root, "f"+itoa(i)+".txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, _, truncated := countWorkspaceEntries(root)
	if !truncated || files == 0 || files > workspaceScanLimit {
		t.Fatalf("应截断统计, got files=%d truncated=%v", files, truncated)
	}
}

// itoa 避免引入 strconv 只为拼文件名(测试内小工具)。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf []byte
	for n > 0 {
		buf = append([]byte{byte('0' + n%10)}, buf...)
		n /= 10
	}
	return string(buf)
}
