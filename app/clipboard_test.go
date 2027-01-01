package main

import (
	"bytes"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// stubClipboard 用假实现替换剪贴板读取,返回给定路径/位图(或错误),测试结束自动还原。
// 两个读取器都要替换:否则测试机会真的去读系统剪贴板,断言随剪贴板内容漂移。
func stubClipboard(t *testing.T, paths []string, err error) {
	t.Helper()
	old := clipboardFilePathReader
	clipboardFilePathReader = func() ([]string, error) { return paths, err }
	oldImg := clipboardImageReader
	clipboardImageReader = func() ([]byte, string, error) { return nil, "", nil }
	t.Cleanup(func() {
		clipboardFilePathReader = old
		clipboardImageReader = oldImg
	})
}

// stubClipboardBitmap 替换剪贴板位图读取(文件路径读取返回空)。
func stubClipboardBitmap(t *testing.T, data []byte, kind string) {
	t.Helper()
	stubClipboard(t, nil, nil)
	clipboardImageReader = func() ([]byte, string, error) { return data, kind, nil }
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
	if res.Images[0].Path != img {
		t.Fatalf("粘贴的文件应原样返回原始路径(不复制),实际 %q", res.Images[0].Path)
	}
}

// TestPasteClipboardNoFiles 剪贴板没有文件也没有图片对象(纯文本)时两个标记都为 false,
// 前端据此回退到原有文本粘贴逻辑。
func TestPasteClipboardNoFiles(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := newTestApp(t)

	stubClipboard(t, nil, nil)
	res := a.PasteClipboardAttachments("conv1")
	if res.HasFiles || res.HasImages {
		t.Fatalf("剪贴板无文件/图片时不应标记已处理,实际 %+v", res)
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
	if res.HasFiles || res.HasImages {
		t.Fatal("读取失败时不应标记已处理")
	}
}

// TestPasteClipboardBitmap 剪贴板里是图片对象(CF_DIB,没有本地路径)时,
// 必须落盘成 PNG 并作为图片附件返回,而不是让前端去 WebView 里找 File。
func TestPasteClipboardBitmap(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := newTestApp(t)

	// 1x1 24 位 DIB,像素为纯蓝(BGR: ff 00 00)
	pixels := []byte{0xff, 0x00, 0x00, 0x00}
	stubClipboardBitmap(t, makeDIB(1, 1, 24, biRGB, [4]uint32{}, nil, pixels), "dib")

	res := a.PasteClipboardAttachments("conv1")
	if !res.HasImages {
		t.Fatalf("剪贴板有图片对象时应标记 HasImages,实际 %+v", res)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("不应有错误: %+v", res.Errors)
	}
	if len(res.Images) != 1 {
		t.Fatalf("应返回一个图片附件,实际 %+v", res.Images)
	}
	img := res.Images[0]
	if filepath.Ext(img.Path) != ".png" {
		t.Fatalf("落盘扩展名 = %q,期望 .png", filepath.Ext(img.Path))
	}
	raw, err := os.ReadFile(img.Path)
	if err != nil {
		t.Fatalf("落盘文件读不到: %v", err)
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatalf("落盘内容不是合法 PNG: %v", err)
	}
}

// TestPasteClipboardBitmapBroken 位图无法解析时仍标记 HasImages(前端不再重试 WebView 逻辑),
// 同时给出可读的错误说明。
func TestPasteClipboardBitmapBroken(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := newTestApp(t)

	stubClipboardBitmap(t, []byte{0x28, 0, 0, 0}, "dib")
	res := a.PasteClipboardAttachments("conv1")
	if !res.HasImages {
		t.Fatal("位图解析失败时仍应标记 HasImages")
	}
	if len(res.Errors) != 1 {
		t.Fatalf("应返回一条错误说明,实际 %+v", res.Errors)
	}
	if len(res.Images) != 0 {
		t.Fatalf("不应产生附件,实际 %+v", res.Images)
	}
}
