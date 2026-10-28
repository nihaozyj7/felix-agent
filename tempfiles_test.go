package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestSweepTempImages 校验只删超过保留期的图片临时文件,新鲜文件与目录保留;
// 整个目录被清空后一并删除。
func TestSweepTempImages(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	base, err := appDataDir()
	if err != nil {
		t.Fatalf("取应用数据目录失败:%v", err)
	}
	root := filepath.Join(base, "temp")
	convDir := filepath.Join(root, "conv-1")
	pasted := filepath.Join(root, "pasted")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatalf("创建目录失败:%v", err)
	}
	if err := os.MkdirAll(pasted, 0o755); err != nil {
		t.Fatalf("创建目录失败:%v", err)
	}

	oldTime := time.Now().Add(-tempImageMaxAge - time.Hour)
	writeFile := func(path string, mtime time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatalf("写文件失败:%v", err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatalf("改时间失败:%v", err)
		}
	}
	staleConv := filepath.Join(convDir, "stale.png")
	writeFile(staleConv, oldTime)
	freshConv := filepath.Join(convDir, "fresh.png")
	writeFile(freshConv, time.Now())

	stalePastedDir := filepath.Join(root, "dead-conv")
	if err := os.MkdirAll(stalePastedDir, 0o755); err != nil {
		t.Fatalf("创建目录失败:%v", err)
	}
	writeFile(filepath.Join(stalePastedDir, "old.png"), oldTime)

	removed := SweepTempImages()

	if removed < 2 {
		t.Errorf("应至少删除 2 个陈旧文件,实际 %d", removed)
	}
	if _, err := os.Stat(staleConv); !os.IsNotExist(err) {
		t.Errorf("陈旧文件应被删除: %s", staleConv)
	}
	if _, err := os.Stat(freshConv); err != nil {
		t.Errorf("新鲜文件不应被删除: %s", freshConv)
	}
	if _, err := os.Stat(stalePastedDir); !os.IsNotExist(err) {
		t.Errorf("被清空的子目录应一并删除: %s", stalePastedDir)
	}
	if _, err := os.Stat(convDir); err != nil {
		t.Errorf("仍有新鲜文件的目录不应被删除: %s", convDir)
	}
}

// TestSweepTempImagesNoDir temp 目录不存在时静默返回 0(不 panic、不报错)。
func TestSweepTempImagesNoDir(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	if got := SweepTempImages(); got != 0 {
		t.Fatalf("无 temp 目录时应返回 0,实际 %d", got)
	}
}
