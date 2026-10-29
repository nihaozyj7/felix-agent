package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* 附件持久目录:复制到 %AppData%\Felix\attachments\<对话id>\,同路径短路、重名加序号。 */

// setupAttachEnv 把 APPDATA 隔离到临时目录(附件目录随之落在临时区)。
func setupAttachEnv(t *testing.T) {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())
}

// writeTempFile 在 dir 下写一个内容为 content 的文件,返回其路径。
func writeTempFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}
	return p
}

// TestPersistAttachmentCopies 校验源文件被复制进对话附件目录,内容一致且源文件保留。
func TestPersistAttachmentCopies(t *testing.T) {
	setupAttachEnv(t)
	src := writeTempFile(t, t.TempDir(), "cat.gif", "GIF89a-data")

	dst, err := persistAttachment("conv1", src)
	if err != nil {
		t.Fatalf("persistAttachment 失败: %v", err)
	}
	dir, err := attachmentDir("conv1")
	if err != nil {
		t.Fatalf("attachmentDir 失败: %v", err)
	}
	if filepath.Dir(dst) != dir {
		t.Fatalf("目标目录=%q,期望 %q", filepath.Dir(dst), dir)
	}
	if filepath.Base(dst) != "cat.gif" {
		t.Fatalf("目标文件名=%q,期望 cat.gif", filepath.Base(dst))
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "GIF89a-data" {
		t.Fatalf("复制内容不一致: %q err=%v", string(got), err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("源文件不应被移动或删除: %v", err)
	}
}

// TestPersistAttachmentSamePathTwice 校验同一文件重复登记不产生副本(路径相同)。
func TestPersistAttachmentSamePathTwice(t *testing.T) {
	setupAttachEnv(t)
	src := writeTempFile(t, t.TempDir(), "a.png", "PNG")
	first, err := persistAttachment("conv1", src)
	if err != nil {
		t.Fatalf("第一次失败: %v", err)
	}
	// 用第一次的结果再登记一次:已在附件目录内,应原样返回
	second, err := persistAttachment("conv1", first)
	if err != nil {
		t.Fatalf("第二次失败: %v", err)
	}
	if first != second {
		t.Fatalf("重复登记产生了副本: %q vs %q", first, second)
	}
}

// TestPersistAttachmentNameConflict 校验同名不同源文件追加序号,不互相覆盖。
func TestPersistAttachmentNameConflict(t *testing.T) {
	setupAttachEnv(t)
	srcA := writeTempFile(t, t.TempDir(), "same.txt", "AAA")
	srcB := writeTempFile(t, t.TempDir(), "same.txt", "BBB")

	a, err := persistAttachment("conv1", srcA)
	if err != nil {
		t.Fatalf("A 失败: %v", err)
	}
	b, err := persistAttachment("conv1", srcB)
	if err != nil {
		t.Fatalf("B 失败: %v", err)
	}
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

// TestPersistAttachmentDifferentConv 校验附件按对话隔离(不同对话互不可见)。
func TestPersistAttachmentDifferentConv(t *testing.T) {
	setupAttachEnv(t)
	src := writeTempFile(t, t.TempDir(), "x.mp4", "video")
	a, err := persistAttachment("conv1", src)
	if err != nil {
		t.Fatalf("conv1 失败: %v", err)
	}
	b, err := persistAttachment("conv2", src)
	if err != nil {
		t.Fatalf("conv2 失败: %v", err)
	}
	if filepath.Dir(a) == filepath.Dir(b) {
		t.Fatalf("不同对话的附件落到同一目录: %q", filepath.Dir(a))
	}
}

// TestPersistAttachmentErrors 校验目录/空路径/不存在文件被拒绝。
func TestPersistAttachmentErrors(t *testing.T) {
	setupAttachEnv(t)
	dir := t.TempDir()
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"目录", dir, "不是文件"},
		{"空路径", "  ", "路径为空"},
		{"不存在", filepath.Join(dir, "nope.png"), "无法读取文件"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := persistAttachment("conv1", c.src); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("错误=%v,期望包含 %q", err, c.want)
			}
		})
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

// TestClearAttachments 校验删除对话附件目录后文件确实消失。
func TestClearAttachments(t *testing.T) {
	setupAttachEnv(t)
	src := writeTempFile(t, t.TempDir(), "keep.txt", "x")
	dst, err := persistAttachment("conv1", src)
	if err != nil {
		t.Fatalf("persistAttachment 失败: %v", err)
	}
	clearAttachments("conv1")
	if fileExists(dst) {
		t.Fatalf("删除对话后附件仍存在: %q", dst)
	}
	// 其它对话不受影响
	other, err := persistAttachment("conv2", src)
	if err != nil {
		t.Fatalf("conv2 失败: %v", err)
	}
	clearAttachments("conv1")
	if !fileExists(other) {
		t.Fatalf("误删了其它对话的附件: %q", other)
	}
}
