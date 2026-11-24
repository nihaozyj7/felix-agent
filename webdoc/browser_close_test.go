//go:build windows

package webdoc

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// lockFileExclusive 以「不允许删除」的共享模式打开文件(模拟浏览器子进程/系统索引
// 仍持有配置目录里的文件句柄:此时 RemoveAll 会失败)。返回的句柄由调用方关闭。
func lockFileExclusive(t *testing.T, path string) windows.Handle {
	t.Helper()
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatalf("路径转换失败: %v", err)
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("独占打开文件失败: %v", err)
	}
	return h
}

// TestRemoveDirWithRetryDelaysWaitsForHandleRelease 目录被占用时,退避重试会在句柄
// 释放之后把目录删掉——这是「收尾立刻返回、后台继续删」的前提。
func TestRemoveDirWithRetryDelaysWaitsForHandleRelease(t *testing.T) {
	dir, err := os.MkdirTemp("", "bee-webdoc-test-")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "locked.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("写入文件失败: %v", err)
	}
	h := lockFileExclusive(t, file)
	release := time.AfterFunc(400*time.Millisecond, func() { _ = windows.CloseHandle(h) })
	defer release.Stop()

	// 占用期间的同步删除必然失败(证明同步窗口确实可能删不掉)
	if err := removeDirWithRetry(dir, 2, 50*time.Millisecond); err == nil {
		t.Fatal("文件被独占占用时删除本应失败")
	}
	// 后台退避重试(总窗口约 800ms)覆盖到句柄释放时刻,最终应删除成功
	if err := removeDirWithRetryDelays(dir, []time.Duration{
		100 * time.Millisecond, 100 * time.Millisecond, 100 * time.Millisecond,
		100 * time.Millisecond, 100 * time.Millisecond, 100 * time.Millisecond,
		100 * time.Millisecond, 100 * time.Millisecond,
	}); err != nil {
		t.Fatalf("退避重试应最终删除成功: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("目录应已被删除,实际: %v", err)
	}
}

// TestDiscardProfileDirAsync 同步删不掉时 discardProfileDir 立即返回,由后台删掉目录。
func TestDiscardProfileDirAsync(t *testing.T) {
	dir, err := os.MkdirTemp("", "bee-webdoc-test-")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "locked.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("写入文件失败: %v", err)
	}
	h := lockFileExclusive(t, file)
	release := time.AfterFunc(1200*time.Millisecond, func() { _ = windows.CloseHandle(h) })
	defer release.Stop()

	start := time.Now()
	discardProfileDir(dir)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("discardProfileDir 应快速返回,实际耗时 %v", elapsed)
	}
	// 后台重试窗口约 2.4 秒,句柄释放后目录应被删掉
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("后台重试最终仍未删除目录")
}
