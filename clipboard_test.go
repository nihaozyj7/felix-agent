package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// stubClipboard 用假实现替换剪贴板读取,返回给定路径(或错误),测试结束自动还原。
func stubClipboard(t *testing.T, paths []string, err error) {
	t.Helper()
	old := clipboardFilePathReader
	clipboardFilePathReader = func() ([]string, error) { return paths, err }
	t.Cleanup(func() { clipboardFilePathReader = old })
}

// TestPasteClipboardAttachments 剪贴板含文件时按统一规则分流:
// 图片进附件、其它文件与目录进文件附件,并标记 HasFiles。
func TestPasteClipboardAttachments(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := newTestApp(t)
	dir := t.TempDir()

	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, []byte("\x89PNG\r\n\x1a\nfake"), 0o644); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(txt, []byte("# hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "folder")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	stubClipboard(t, []string{img, txt, sub}, nil)
	res := a.PasteClipboardAttachments("conv1")

	if !res.HasFiles {
		t.Fatal("剪贴板有文件时应标记 HasFiles")
	}
	if len(res.Images) != 1 || len(res.Paths) != 2 {
		t.Fatalf("分流结果不符: images=%+v paths=%+v", res.Images, res.Paths)
	}
	attDir, err := attachmentDir("conv1")
	if err != nil {
		t.Fatalf("attachmentDir: %v", err)
	}
	if filepath.Dir(res.Images[0].Path) != attDir {
		t.Fatalf("粘贴的图片应复制进对话附件目录,实际 %q", res.Images[0].Path)
	}
}

// TestPasteClipboardNoFiles 剪贴板没有文件格式(纯文本/截图)时返回 HasFiles=false,
// 前端据此回退到原有文本/截图粘贴逻辑。
func TestPasteClipboardNoFiles(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := newTestApp(t)

	stubClipboard(t, nil, nil)
	res := a.PasteClipboardAttachments("conv1")
	if res.HasFiles {
		t.Fatal("剪贴板无文件时不应标记 HasFiles")
	}
	if len(res.Images) != 0 || len(res.Paths) != 0 || len(res.Errors) != 0 {
		t.Fatalf("应返回空结果,实际 %+v", res)
	}
}

// TestPasteClipboardOccupied 剪贴板打不开(被其它程序占用)时返回错误说明,由前端提示。
func TestPasteClipboardOccupied(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := newTestApp(t)

	stubClipboard(t, nil, errors.New("剪贴板正被其它程序占用,请稍后重试"))
	res := a.PasteClipboardAttachments("conv1")
	if len(res.Errors) != 1 {
		t.Fatalf("应返回一条错误说明,实际 %+v", res.Errors)
	}
	if res.HasFiles {
		t.Fatal("读取失败时不应标记 HasFiles")
	}
}
