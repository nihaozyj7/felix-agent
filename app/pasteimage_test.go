package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDecodeImageDataURI data URI 解析:正常 base64 图片、扩展名推断、各类非法输入。
func TestDecodeImageDataURI(t *testing.T) {
	png := base64.StdEncoding.EncodeToString([]byte("fakepngdata"))
	cases := []struct {
		name    string
		in      string
		wantExt string
		wantErr bool
	}{
		{"png", "data:image/png;base64," + png, ".png", false},
		{"jpeg", "data:image/jpeg;base64," + png, ".jpg", false},
		{"gif", "data:image/gif;base64," + png, ".gif", false},
		{"未知图片类型回退 png", "data:image/x-icon;base64," + png, ".png", false},
		{"非 data URI", "http://x/a.png", "", true},
		{"缺逗号", "data:image/png;base64", "", true},
		{"非 base64", "data:image/png,abc", "", true},
		{"非图片", "data:text/plain;base64," + png, "", true},
		{"base64 损坏", "data:image/png;base64,!!!!", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data, ext, err := decodeImageDataURI(c.in)
			if c.wantErr {
				if err == nil {
					t.Fatalf("应报错,实际 data=%q ext=%q", data, ext)
				}
				return
			}
			if err != nil {
				t.Fatalf("不应报错: %v", err)
			}
			if ext != c.wantExt {
				t.Fatalf("扩展名 = %q, want %q", ext, c.wantExt)
			}
			if len(data) == 0 {
				t.Fatal("解码结果不应为空")
			}
		})
	}
}

// TestPastedFileName 文件名生成:默认名、补扩展名、非法字符替换。
func TestPastedFileName(t *testing.T) {
	if got := pastedFileName("", ".png"); !strings.HasSuffix(got, "粘贴图片.png") {
		t.Fatalf("空名字应给默认名,实际 %q", got)
	}
	if got := pastedFileName("shot", ".jpg"); !strings.HasSuffix(got, "shot.jpg") {
		t.Fatalf("缺扩展名应补上,实际 %q", got)
	}
	if got := pastedFileName("a:b*c?.png", ".png"); strings.ContainsAny(got, `:*?`) {
		t.Fatalf("非法字符应被替换,实际 %q", got)
	}
}

// TestSavePastedImageEndToEnd 粘贴图片落盘:写入对话附件目录、文件内容正确、失败返回 Error。
func TestSavePastedImageEndToEnd(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir()) // 隔离:附件写到临时数据目录
	a := newTestApp(t)
	payload := []byte("hello-image")
	uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString(payload)

	pi := a.SavePastedImage("conv1", uri, "shot.png")
	if pi.Error != "" {
		t.Fatalf("不应失败: %s", pi.Error)
	}
	if pi.DataURI != "" {
		t.Fatal("不应把截图内容再 base64 回传(缩略图按路径取),dataUri 应为空")
	}
	if pi.Path == "" {
		t.Fatal("落盘后必须带路径:前端与发送链路都只认路径")
	}
	data, err := os.ReadFile(pi.Path)
	if err != nil {
		t.Fatalf("读回文件失败: %v", err)
	}
	if string(data) != string(payload) {
		t.Fatalf("文件内容不符: %q", string(data))
	}
	if filepath.Ext(pi.Path) != ".png" {
		t.Fatalf("扩展名应保留 .png,实际 %q", pi.Path)
	}
	attDir, derr := attachmentDir("conv1")
	if derr != nil {
		t.Fatalf("attachmentDir: %v", derr)
	}
	if dir := filepath.Dir(pi.Path); dir != attDir {
		t.Fatalf("应落在对话附件目录 %q 下,实际 %q", attDir, dir)
	}
	if filepath.Base(pi.Path) != "shot.png" {
		t.Fatalf("应保留原始文件名,实际 %q", filepath.Base(pi.Path))
	}
	// 同名再粘一次:追加序号,不覆盖已有附件
	again := a.SavePastedImage("conv1", uri, "shot.png")
	if again.Error != "" {
		t.Fatalf("第二次不应失败: %s", again.Error)
	}
	if again.Path == pi.Path {
		t.Fatalf("同名附件被覆盖: %q", again.Path)
	}

	bad := a.SavePastedImage("conv1", "data:text/plain;base64,Zm9v", "a.txt")
	if bad.Error == "" {
		t.Fatal("非图片应返回 Error")
	}
}
