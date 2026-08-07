
package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 中间级 symlink + 深路径不存在 → secureWriteTarget 必须拒绝
func TestSecureWriteTargetSymlinkEscape(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 在 ws 下建 link → outside(Windows 上 junction 需要权限,用 Go symlink)
	link := filepath.Join(ws, "link")
	if err := os.Symlink(outside, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("无权限创建 symlink,跳过")
		}
		t.Fatal(err)
	}
	// 词法上在工作区内,但真实路径在外部
	target := filepath.Join(link, "sub", "deep", "file.txt")
	if err := secureWriteTarget(ws, target); err == nil {
		t.Fatal("中间 symlink 逃逸未被拦截")
	}
	// 正常写入路径应放行
	ok := filepath.Join(ws, "a", "b", "c.txt")
	if err := secureWriteTarget(ws, ok); err != nil {
		t.Fatalf("正常路径被误拒: %v", err)
	}
	// 已存在的目标文件是 symlink → 拒绝
	linkFile := filepath.Join(ws, "lf")
	if err := os.Symlink(filepath.Join(outside, "x.txt"), linkFile); err == nil {
		if err := secureWriteTarget(ws, linkFile); err == nil {
			t.Fatal("目标为符号链接未被拦截")
		}
	}
	// 词法逃逸
	if err := secureWriteTarget(ws, filepath.Join(ws, "..", "evil.txt")); err == nil {
		t.Fatal("词法逃逸未被拦截")
	}
}
