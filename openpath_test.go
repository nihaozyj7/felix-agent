package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= 气泡路径点击打开(openpath.go) ================= */

func TestInspectPath(t *testing.T) {
	dir := t.TempDir()
	a := &App{}

	// 不存在的路径
	if r := a.InspectPath(filepath.Join(dir, "nope.txt")); r.Exists || r.Error == "" {
		t.Fatalf("不存在应报错: %+v", r)
	}

	// 目录
	sub := filepath.Join(dir, "sub")
	_ = os.MkdirAll(sub, 0o755)
	if r := a.InspectPath(sub); !r.Exists || !r.IsDir {
		t.Fatalf("目录探测错误: %+v", r)
	}

	// 文本文件(无 NUL)→ isText
	txt := filepath.Join(dir, "a.txt")
	_ = os.WriteFile(txt, []byte("hello 中文\nsecond line"), 0o644)
	r := a.InspectPath(txt)
	if !r.Exists || r.IsDir || r.IsExecutable || !r.IsText || r.Size != int64(len("hello 中文\nsecond line")) {
		t.Fatalf("文本探测错误: %+v", r)
	}

	// 二进制文件(含 NUL)→ 非文本
	bin := filepath.Join(dir, "b.bin")
	_ = os.WriteFile(bin, []byte{0x00, 0x01, 0x02}, 0o644)
	if r := a.InspectPath(bin); !r.Exists || r.IsText {
		t.Fatalf("二进制应标记为非文本: %+v", r)
	}

	// exe 扩展名(大小写不敏感)
	exe := filepath.Join(dir, "tool.EXE")
	_ = os.WriteFile(exe, []byte("MZfake"), 0o644)
	if r := a.InspectPath(exe); !r.IsExecutable {
		t.Fatalf("exe 应标记可执行: %+v", r)
	}
	// Windows 尾部点/空格绕过写法也必须识别为 exe
	if r := a.InspectPath(exe + "."); !r.IsExecutable {
		t.Fatalf("尾部点的 exe 应仍标记可执行: %+v", r)
	}
	if r := a.InspectPath(exe + " "); !r.IsExecutable {
		t.Fatalf("尾部空格的 exe 应仍标记可执行: %+v", r)
	}
}

// 交付卡片渲染时探测附件是否还在磁盘上:存在的 true,不存在/空路径 false
func TestPathsExist(t *testing.T) {
	dir := t.TempDir()
	a := &App{}

	file := filepath.Join(dir, "out.md")
	_ = os.WriteFile(file, []byte("hi"), 0o644)
	sub := filepath.Join(dir, "sub")
	_ = os.MkdirAll(sub, 0o755)
	gone := filepath.Join(dir, "gone.md")

	in := []string{file, gone, sub, "", `"` + file + `"`}
	want := []bool{true, false, true, false, true}
	got := a.PathsExist(in)
	if len(got) != len(want) {
		t.Fatalf("返回长度应与入参一致: got=%v want=%v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 项(%q) = %v, want %v", i, in[i], got[i], want[i])
		}
	}
}

// 交付卡片上工作区外文件的「打开所在位置」:路径无效时必须报错
// (有效路径会真的拉起资源管理器,故不在此断言,避免测试弹窗)。
func TestRevealInExplorer(t *testing.T) {
	dir := t.TempDir()
	a := &App{}

	if got := a.RevealInExplorer("  "); got == "" {
		t.Fatal("空路径应报错")
	}
	if got := a.RevealInExplorer(filepath.Join(dir, "nope.txt")); got == "" {
		t.Fatal("不存在的文件应报错")
	}
}

func TestReadTextPreview(t *testing.T) {
	dir := t.TempDir()
	a := &App{}

	// 正常文本(含中文,UTF-8)
	p := filepath.Join(dir, "note.md")
	_ = os.WriteFile(p, []byte("# 标题\n你好世界"), 0o644)
	r := a.ReadTextPreview(p)
	if r.Error != "" || !strings.Contains(r.Content, "你好世界") || r.Truncated {
		t.Fatalf("预览错误: %+v", r)
	}

	// GBK 编码文本 → 转码为 UTF-8
	gbk := []byte{0xC4, 0xE3, 0xBA, 0xC3} // "你好" GBK
	pg := filepath.Join(dir, "gbk.txt")
	_ = os.WriteFile(pg, gbk, 0o644)
	if r := a.ReadTextPreview(pg); r.Error != "" || r.Content != "你好" {
		t.Fatalf("GBK 应转码为 UTF-8: %+v", r)
	}

	// 超限文件 → 报错
	big := filepath.Join(dir, "big.log")
	_ = os.WriteFile(big, make([]byte, textPreviewMax+1), 0o644)
	if r := a.ReadTextPreview(big); r.Error == "" {
		t.Fatalf("超限应报错: %+v", r)
	}

	// 不存在 → 报错
	if r := a.ReadTextPreview(filepath.Join(dir, "x.txt")); r.Error == "" {
		t.Fatal("不存在应报错")
	}
}
