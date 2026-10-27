package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

/* ================= 工具写文件的原子性与编码安全 ================= */

func TestAtomicWriteFileCreatesAndOverwrites(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")

	if err := atomicWriteFile(p, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readFileString(t, p); got != "v1" {
		t.Fatalf("首次写入 = %q", got)
	}

	if err := atomicWriteFile(p, []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readFileString(t, p); got != "v2" {
		t.Fatalf("覆盖写入 = %q", got)
	}

	// 临时文件不应残留
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".felix-tmp-") {
			t.Fatalf("临时文件残留: %s", e.Name())
		}
	}
}

func TestAtomicWriteFilePreservesMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不支持 POSIX 权限位")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "script.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := atomicWriteFile(p, []byte("#!/bin/sh\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Fatalf("权限被改写为 %o, 期望 755(应沿用原文件权限)", got)
	}
}

func TestRequireUTF8Text(t *testing.T) {
	cases := []struct {
		name    string
		data    []byte
		wantErr bool
	}{
		{"UTF8", []byte("中文内容\n"), false},
		{"ASCII", []byte("plain"), false},
		{"GBK", []byte{0xD6, 0xD0, 0xCE, 0xC4}, true},          // "中文" 的 GBK 编码
		{"UTF16LE", []byte{0xFF, 0xFE, 0x2D, 0x4E}, true},      // BOM + "中"
	}
	for _, c := range cases {
		err := requireUTF8Text("f.txt", c.data)
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v, wantErr = %v", c.name, err, c.wantErr)
		}
	}
}

func readFileString(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEditRejectsNonUTF8File(t *testing.T) {
	ws := t.TempDir()
	p := filepath.Join(ws, "gbk.txt")
	// GBK 编码的 "中文内容"
	if err := os.WriteFile(p, []byte{0xD6, 0xD0, 0xCE, 0xC4, 0xC4, 0xDA, 0xC8, 0xDD}, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := callTool(t, "edit", ws, map[string]any{"path": "gbk.txt", "old": "\xd6", "new": "x"})
	if err == nil {
		t.Fatal("非 UTF-8 文件应被 edit 拒绝")
	}
	if !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("错误信息应说明编码问题: %v", err)
	}
	// 原文件必须原样保留
	if got := readFileString(t, p); len(got) != 8 {
		t.Fatalf("文件被改动: %q", got)
	}
}

func TestWriteToolOverwritesAtomically(t *testing.T) {
	ws := t.TempDir()
	if _, err := callTool(t, "write", ws, map[string]any{"path": "sub/a.txt", "content": "第一版"}); err != nil {
		t.Fatal(err)
	}
	if _, err := callTool(t, "write", ws, map[string]any{"path": "sub/a.txt", "content": "第二版"}); err != nil {
		t.Fatal(err)
	}
	if got := readFileString(t, filepath.Join(ws, "sub", "a.txt")); got != "第二版" {
		t.Fatalf("内容 = %q", got)
	}
}
