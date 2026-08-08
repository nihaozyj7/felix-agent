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

/* ================= 路径候选解析(openpath.go ResolvePath) ================= */

func TestResolvePath(t *testing.T) {
	/* 隔离:工作区索引落在 APPDATA 下,切到临时目录避免污染真实数据 */
	t.Setenv("APPDATA", t.TempDir())
	dir := t.TempDir()
	a := &App{}
	convId := "test-conv"

	// 1. 绝对路径:存在 → 返回解析结果;不存在 → exists=false
	absFile := filepath.Join(dir, "abs.go")
	_ = os.WriteFile(absFile, []byte("package main"), 0o644)
	if r := a.ResolvePath(convId, absFile); !r.Exists || r.Resolved != absFile {
		t.Fatalf("绝对路径应解析成功: %+v", r)
	}
	if r := a.ResolvePath(convId, filepath.Join(dir, "nope.go")); r.Exists {
		t.Fatalf("不存在的绝对路径应失败: %+v", r)
	}
	// unix 风格绝对路径(Windows 上通常不存在)
	if r := a.ResolvePath(convId, "/etc/hosts"); r.Exists {
		t.Fatalf("unix 路径在 Windows 上应不存在: %+v", r)
	}

	// 2. 工作区匹配:相对路径直接拼接
	ws := filepath.Join(dir, "ws")
	_ = os.MkdirAll(filepath.Join(ws, "src"), 0o755)
	_ = os.WriteFile(filepath.Join(ws, "src", "main.go"), []byte("package main"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "README.md"), []byte("# readme"), 0o644)
	// 注册工作区映射(set 内部基于磁盘最新合并后写回,勿再手动 save 同一实例)
	idx, _ := loadWorkspaceIndex()
	_ = idx.set(convId, ws)
	defer func() {
		idx, _ := loadWorkspaceIndex()
		_ = idx.remove(convId)
	}()

	// ./ 相对路径 → 工作区拼接
	if r := a.ResolvePath(convId, "./src/main.go"); !r.Exists || r.Resolved != filepath.Join(ws, "src", "main.go") {
		t.Fatalf("./ 相对路径应解析到工作区: %+v", r)
	}

	// 单文件名 → 工作区根目录匹配
	if r := a.ResolvePath(convId, "README.md"); !r.Exists || r.Resolved != filepath.Join(ws, "README.md") {
		t.Fatalf("单文件名应匹配工作区: %+v", r)
	}

	// 单文件名(子目录)→ 递归匹配
	if r := a.ResolvePath(convId, "main.go"); !r.Exists || r.Resolved != filepath.Join(ws, "src", "main.go") {
		t.Fatalf("子目录单文件名应递归匹配: %+v", r)
	}

	// 工作区没有的文件 → 失败
	if r := a.ResolvePath(convId, "missing.go"); r.Exists {
		t.Fatalf("工作区不存在的文件应失败: %+v", r)
	}

	// 3. 防逃逸:../ 越出工作区 → 拒绝
	if r := a.ResolvePath(convId, "../outside.txt"); r.Exists {
		t.Fatalf("越出工作区的相对路径应被拒绝: %+v", r)
	}

	// 4. 无工作区的对话 → 失败(仅绝对路径可用)
	if r := a.ResolvePath("no-ws-conv", "./src/main.go"); r.Exists {
		t.Fatalf("无工作区对话的相对路径应失败: %+v", r)
	}
}

func TestIsAbsoluteCandidate(t *testing.T) {
	t.Logf("IsAbs('a:b')=%v", filepath.IsAbs("a:b"))
	cases := map[string]bool{
		`C:\Users\x\a.go`: true,
		`C:/Users/x/a.go`: true,
		`c:\a\b`:          true,
		`\\server\share`:  true,
		`/etc/hosts`:      true,
		`src/main.go`:     false,
		`main.go`:         false,
		`./rel/path`:      false,
		`../rel`:          false,
		`a:b`:             false, // 无盘符后斜杠,不视为绝对路径
	}
	for p, want := range cases {
		if got := isAbsoluteCandidate(p); got != want {
			t.Errorf("isAbsoluteCandidate(%q) = %v, want %v", p, got, want)
		}
	}
}
