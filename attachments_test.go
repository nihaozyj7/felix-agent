package main

import (
	"os"
	"path/filepath"
	"testing"
)

/* 粘贴位图落盘目录:%AppData%\Felix\attachments\<对话id>\ —— 同一路径短路、重名加序号。
 * (用户拖入/选择的文件本身不再复制,见 filedrop.go classifyPaths。) */

// setupAttachEnv 把 APPDATA 隔离到临时目录(附件目录随之落在临时区)。
func setupAttachEnv(t *testing.T) {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())
}

// putAttachment 在指定对话的附件目录里写一个文件(模拟粘贴位图落盘),返回其路径。
func putAttachment(t *testing.T, convId, name, content string) string {
	t.Helper()
	dir, err := attachmentDir(convId)
	if err != nil {
		t.Fatalf("attachmentDir 失败: %v", err)
	}
	dst := uniqueFilePath(dir, sanitizeFileName(name))
	if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}
	return dst
}

// TestAttachmentDirPerConv 校验附件目录按对话隔离(不同对话互不可见)。
func TestAttachmentDirPerConv(t *testing.T) {
	setupAttachEnv(t)
	a := putAttachment(t, "conv1", "x.mp4", "video")
	b := putAttachment(t, "conv2", "x.mp4", "video")
	if filepath.Dir(a) == filepath.Dir(b) {
		t.Fatalf("不同对话的附件落到同一目录: %q", filepath.Dir(a))
	}
}

// TestUniqueFilePathConflict 校验同名文件追加序号,不互相覆盖。
func TestUniqueFilePathConflict(t *testing.T) {
	setupAttachEnv(t)
	a := putAttachment(t, "conv1", "same.txt", "AAA")
	b := putAttachment(t, "conv1", "same.txt", "BBB")
	if a == b {
		t.Fatalf("同名文件被覆盖: %q", a)
	}
	if filepath.Base(b) != "same-1.txt" {
		t.Fatalf("冲突文件命名=%q,期望 same-1.txt", filepath.Base(b))
	}
	dataA, _ := os.ReadFile(a)
	dataB, _ := os.ReadFile(b)
	if string(dataA) != "AAA" || string(dataB) != "BBB" {
		t.Fatalf("内容串了: A=%q B=%q", string(dataA), string(dataB))
	}
}

// TestSanitizeFileName 校验非法字符被替换、空名有兜底。
func TestSanitizeFileName(t *testing.T) {
	cases := map[string]string{
		`a<b>c:d"e|f?g*h.png`: "a_b_c_d_e_f_g_h.png",
		"  ":                  "未命名附件",
		"..":                  "未命名附件",
		"正常名字.txt":            "正常名字.txt",
	}
	for in, want := range cases {
		if got := sanitizeFileName(in); got != want {
			t.Fatalf("sanitizeFileName(%q)=%q,期望 %q", in, got, want)
		}
	}
}

// TestClearAttachments 校验删除对话附件目录后文件确实消失,其它对话不受影响。
func TestClearAttachments(t *testing.T) {
	setupAttachEnv(t)
	dst := putAttachment(t, "conv1", "keep.txt", "x")
	other := putAttachment(t, "conv2", "keep.txt", "x")
	clearAttachments("conv1")
	if fileExists(dst) {
		t.Fatalf("删除对话后附件仍存在: %q", dst)
	}
	if !fileExists(other) {
		t.Fatalf("误删了其它对话的附件: %q", other)
	}
}
