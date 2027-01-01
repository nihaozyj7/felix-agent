package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
)

// TestPasteFileName 校验粘贴文件名:时间戳 + 内容嗅探扩展名 + 重名加序号
func TestPasteFileName(t *testing.T) {
	now := time.Date(2026, 3, 4, 15, 4, 5, 0, time.Local)
	cases := []struct {
		name string
		text string
		want string
	}{
		{"普通文本存成 markdown", "一段很长的说明文字", "paste-20260304-150405.md"},
		{"JSON 对象存成 json", "{\n  \"a\": 1\n}", "paste-20260304-150405.json"},
		{"JSON 数组存成 json", "[1, 2, 3]", "paste-20260304-150405.json"},
		{"非法 JSON 仍是 markdown", "{\n  a: 1,\n}", "paste-20260304-150405.md"},
		{"代码片段仍是 markdown", "func main() {}", "paste-20260304-150405.md"},
	}
	dir := t.TempDir()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := pasteFileName(c.text, dir, now); got != c.want {
				t.Fatalf("pasteFileName(%q) = %q, 期望 %q", c.text, got, c.want)
			}
		})
	}

	// 同名文件已存在时要让位,不能覆盖上一次粘贴的内容
	first := pasteFileName("x", dir, now)
	if err := os.WriteFile(filepath.Join(dir, first), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := pasteFileName("x", dir, now); got != "paste-20260304-150405-2.md" {
		t.Fatalf("同名时文件名 = %q, 期望 paste-20260304-150405-2.md", got)
	}
}

// TestPasteFilesRoundTrip 校验回退前的暂存与写回:暂存能读回内容,写回后目录内容一致
func TestPasteFilesRoundTrip(t *testing.T) {
	ws := t.TempDir()
	dir := pasteDir(ws)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte("内容 A"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	saved := snapshotPasteFiles(ws)
	if len(saved) != 2 {
		t.Fatalf("暂存文件数 = %d, 期望 2", len(saved))
	}

	// 模拟 HardReset 把未跟踪文件清空
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	restorePasteFiles("conv-test", ws, saved)
	data, err := os.ReadFile(filepath.Join(dir, "a.md"))
	if err != nil {
		t.Fatalf("写回失败:%v", err)
	}
	if string(data) != "内容 A" {
		t.Fatalf("写回内容 = %q, 期望 %q", string(data), "内容 A")
	}
}

// TestSavePastedText 端到端:落盘位置在对话工作区内(模型可自由读写)、内容原样保存
func TestSavePastedText(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	app := &App{}
	pf, err := app.SavePastedText("cPasteTest", "第一行\n第二行\n")
	if err != nil {
		t.Fatalf("SavePastedText 失败:%v", err)
	}
	if pf.Name == "" || pf.Path == "" || pf.IsDir {
		t.Fatalf("返回的附件不合法:%+v", pf)
	}
	ws, err := workspaceFor("cPasteTest")
	if err != nil {
		t.Fatal(err)
	}
	if !pathInWorkspace(ws, pf.Path) {
		t.Fatalf("粘贴文件落在了工作区外:%s(工作区 %s)", pf.Path, ws)
	}
	if filepath.Dir(filepath.Dir(pf.Path)) != filepath.Join(ws, ".felix") {
		t.Fatalf("粘贴文件不在 .felix/pastes 下:%s", pf.Path)
	}
	data, err := os.ReadFile(pf.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "第一行\n第二行\n" {
		t.Fatalf("落盘内容被改动:%q", string(data))
	}
	if _, err := app.SavePastedText("cPasteTest", "   "); err == nil {
		t.Fatal("空内容应当报错")
	}
}

// TestPasteExcludedFromGit 校验粘贴目录真的被 git 侧忽略规则挡住(否则每粘一次就进一次提交)
func TestPasteExcludedFromGit(t *testing.T) {
	matcher := gitignore.NewMatcher(memoryExcludes())
	ignored := []string{".felix/pastes/paste-1.md", ".felix/pastes/sub/a.json"}
	for _, p := range ignored {
		if !matcher.Match(strings.Split(p, "/"), false) {
			t.Fatalf("粘贴文件 %q 未被 git 忽略", p)
		}
	}
	for _, p := range []string{"main.go", "src/main.go", ".felix/other.md"} {
		if matcher.Match(strings.Split(p, "/"), false) {
			t.Fatalf("普通文件 %q 被误忽略", p)
		}
	}
}

// TestIsPasteVCSExcluded 校验粘贴目录被排除在版本管理之外
func TestIsPasteVCSExcluded(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{".felix/pastes/paste-1.md", true},
		{"./.felix/pastes/paste-1.md", true},
		{pasteDirName, true},
		{".felix/pastes2/a.md", false},
		{"AGENTS.md", false},
		{"src/main.go", false},
	}
	for _, c := range cases {
		if got := isPasteVCSExcluded(c.path); got != c.want {
			t.Fatalf("isPasteVCSExcluded(%q) = %v, 期望 %v", c.path, got, c.want)
		}
	}
}
