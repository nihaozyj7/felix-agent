package main

import (
	"os"
	"path/filepath"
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
