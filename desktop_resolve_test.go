//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// desktop launch 只给程序名时要能在 PATH 里找到;给了不存在的路径则直接报错。
func TestDesktopResolveExe(t *testing.T) {
	dir := t.TempDir()
	// 放一个假 exe(只做存在性解析,不要求真能执行)
	exe := filepath.Join(dir, "felix-test-app.exe")
	if err := os.WriteFile(exe, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 绝对路径存在 → 原样(清理后)返回
	if got, err := desktopResolveExe(exe); err != nil || !strings.HasSuffix(got, "felix-test-app.exe") {
		t.Fatalf("绝对路径解析失败: %q %v", got, err)
	}

	// 只给名字 + PATH 命中 → 找到
	t.Setenv("PATH", dir)
	if got, err := desktopResolveExe("felix-test-app.exe"); err != nil || !strings.HasSuffix(got, "felix-test-app.exe") {
		t.Fatalf("PATH 搜索失败: %q %v", got, err)
	}

	// 目录 → 报错
	if _, err := desktopResolveExe(dir); err == nil || !strings.Contains(err.Error(), "目录") {
		t.Fatalf("目录应报错,got %v", err)
	}

	// 明明是路径却不存在 → 直接报错,不猜
	if _, err := desktopResolveExe(filepath.Join(dir, "nope", "x.exe")); err == nil ||
		!strings.Contains(err.Error(), "路径不存在") {
		t.Fatalf("不存在的路径应报错,got %v", err)
	}

	// 名字完全找不到 → 报错带下一步提示
	if _, err := desktopResolveExe("no-such-app-xyz.exe"); err == nil || !strings.Contains(err.Error(), "PATH") {
		t.Fatalf("找不到应给出 PATH 提示,got %v", err)
	}
}
