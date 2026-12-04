package main

import (
	"bytes"
	"encoding/base64"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* 附件选择器的列目录能力:盘符列表视图、文件夹优先排序、上级目录、读取失败文案。 */

// TestListDirPickerRoots 空路径返回盘符列表(本机至少有系统盘),且盘符条目都标记为目录。
func TestListDirPickerRoots(t *testing.T) {
	a := &App{}
	res := a.ListDirPicker("")
	if res.Error != "" {
		t.Fatalf("盘符视图不应报错:%s", res.Error)
	}
	if len(res.Roots) == 0 || len(res.Entries) != len(res.Roots) {
		t.Fatalf("盘符列表为空或无条目:%+v", res)
	}
	for _, e := range res.Roots {
		if !e.IsDir || e.Path == "" {
			t.Fatalf("盘符条目应是非空目录:%+v", e)
		}
	}
	if res.Path != "" || res.Parent != "" {
		t.Fatalf("盘符视图的 Path/Parent 应为空:%+v", res)
	}
}

// TestListDirPickerEntries 列目录:文件夹排在文件前(各自按名排序),子目录的 Parent 指向父目录。
func TestListDirPickerEntries(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatalf("写文件失败:%v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("写文件失败:%v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatalf("建目录失败:%v", err)
	}

	a := &App{}
	res := a.ListDirPicker(dir)
	if res.Error != "" {
		t.Fatalf("列目录报错:%s", res.Error)
	}
	if res.Path != dir {
		t.Fatalf("Path = %q,期望 %q", res.Path, dir)
	}
	if res.Parent != filepath.Dir(dir) {
		t.Fatalf("Parent = %q,期望 %q", res.Parent, filepath.Dir(dir))
	}
	if len(res.Entries) != 3 {
		t.Fatalf("条目数 = %d,期望 3:%+v", len(res.Entries), res.Entries)
	}
	if !res.Entries[0].IsDir || res.Entries[0].Name != "sub" {
		t.Fatalf("文件夹应排在首位:%+v", res.Entries[0])
	}
	if res.Entries[1].Name != "a.txt" || res.Entries[2].Name != "b.txt" {
		t.Fatalf("文件应各自按名排序:%+v", res.Entries[1:])
	}
	if res.Entries[2].Size != 5 || res.Entries[2].ModUnix <= 0 {
		t.Fatalf("文件应带大小与修改时间:%+v", res.Entries[2])
	}
	// 子目录的上级就是本目录
	sub := a.ListDirPicker(filepath.Join(dir, "sub"))
	if sub.Parent != dir {
		t.Fatalf("子目录 Parent = %q,期望 %q", sub.Parent, dir)
	}
}

// TestReadPickerThumbs 网格缩略图:只处理图片扩展名,结果按入参顺序,非图片与坏文件不出现。
func TestReadPickerThumbs(t *testing.T) {
	dir := t.TempDir()
	big := writeTestPNG(t, dir, "big.png", 800, 400)
	small := writeTestPNG(t, dir, "small.png", 40, 30)
	txt := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(txt, []byte("hello"), 0o600); err != nil {
		t.Fatalf("写文件失败:%v", err)
	}
	// 扩展名是图片、内容不是:应当被吞掉(不能在前端塞一张破图)
	fake := filepath.Join(dir, "fake.png")
	if err := os.WriteFile(fake, []byte("not an image"), 0o600); err != nil {
		t.Fatalf("写文件失败:%v", err)
	}

	a := &App{}
	got := a.ReadPickerThumbs([]string{txt, fake, big, small})
	if len(got) != 2 {
		t.Fatalf("应只返回两张有效图片,实际 %d:%+v", len(got), got)
	}
	if got[0].Path != big || got[1].Path != small {
		t.Fatalf("结果应按入参顺序:%+v", got)
	}
	for _, th := range got {
		if !strings.HasPrefix(th.DataURI, "data:image/") {
			t.Fatalf("缩略图应为图片 data URI:%q", th.DataURI)
		}
	}
	// 大图必须真的被缩小(原图 800x400,长边不超过 pickerThumbMaxSide)
	raw, derr0 := base64.StdEncoding.DecodeString(got[0].DataURI[strings.Index(got[0].DataURI, "base64,")+len("base64,"):])
	if derr0 == nil {
		if cfg, _, derr := image.DecodeConfig(bytes.NewReader(raw)); derr == nil {
			if cfg.Width > pickerThumbMaxSide || cfg.Height > pickerThumbMaxSide {
				t.Fatalf("缩略图未按长边上限缩小:%dx%d", cfg.Width, cfg.Height)
			}
		}
	}
	if n := len(got[0].DataURI); n > 200<<10 {
		t.Fatalf("缩略图过大: %d 字节", n)
	}
}

// TestReadPickerThumbsEmpty 没有图片时返回 nil(前端据此不渲染任何缩略图)。
func TestReadPickerThumbsEmpty(t *testing.T) {
	a := &App{}
	if got := a.ReadPickerThumbs(nil); got != nil {
		t.Fatalf("空入参应返回 nil:%+v", got)
	}
}

// TestListDirPickerMissing 不存在的目录给出可读错误,不 panic。
func TestListDirPickerMissing(t *testing.T) {
	a := &App{}
	res := a.ListDirPicker(filepath.Join(t.TempDir(), "not-exist"))
	if res.Error == "" || len(res.Entries) != 0 {
		t.Fatalf("不存在的目录应报错且无条目:%+v", res)
	}
	if len(res.Roots) == 0 {
		t.Fatalf("出错时仍应带盘符列表:%+v", res)
	}
}
