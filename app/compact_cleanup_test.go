package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestClearCompactDir 删除对话时清掉压缩工作区(archive/notes/runs)。
func TestClearCompactDir(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	convId := "conv-clear"
	root, err := compactRootDir(convId)
	if err != nil {
		t.Fatalf("compactRootDir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "archive"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "archive", "a.md"), []byte("x"), 0o644); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	clearCompactDir(convId)
	if _, err := os.Stat(root); err == nil {
		t.Error("压缩工作区应随对话删除")
	}
	// 再删一次不应 panic(幂等)
	clearCompactDir(convId)
}

// TestCompactRootDirSanitizesConvID 非法对话 id 不能造成路径逃逸。
func TestCompactRootDirSanitizesConvID(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	root, err := compactRootDir("../../evil")
	if err != nil {
		t.Fatalf("compactRootDir: %v", err)
	}
	base, err := appDataDir()
	if err != nil {
		t.Fatalf("appDataDir: %v", err)
	}
	if !pathInWorkspace(filepath.Join(base, "compact"), root) {
		t.Errorf("压缩目录逃逸出数据目录: %s", root)
	}
}
