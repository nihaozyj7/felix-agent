package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDecodeVideoDataURI 粘贴视频解析:data URI、MIME 推扩展名、裸 base64 兜底、各类非法输入。
func TestDecodeVideoDataURI(t *testing.T) {
	payload := base64.StdEncoding.EncodeToString([]byte("fakevideobytes"))
	cases := []struct {
		name    string
		in      string
		fname   string
		wantExt string
		wantErr bool
	}{
		{"mp4", "data:video/mp4;base64," + payload, "a.mp4", ".mp4", false},
		{"quicktime", "data:video/quicktime;base64," + payload, "a.mov", ".mov", false},
		{"二进制流按文件名兜底", "data:application/octet-stream;base64," + payload, "a.webm", ".webm", false},
		{"裸 base64", payload, "a.mkv", ".mkv", false},
		{"未知文件名回退 mp4", payload, "a.bin", ".mp4", false},
		{"非视频类型", "data:image/png;base64," + payload, "a.png", "", true},
		{"缺逗号", "data:video/mp4;base64", "a.mp4", "", true},
		{"非 base64", "data:video/mp4,abc", "a.mp4", "", true},
		{"base64 损坏", "data:video/mp4;base64,!!!!", "a.mp4", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data, ext, err := decodeVideoDataURI(c.in, c.fname)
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

// TestSavePastedVideoEndToEnd 粘贴视频落盘:写入对话附件目录、内容正确、默认名与非视频失败。
func TestSavePastedVideoEndToEnd(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir()) // 隔离:附件写到临时数据目录
	a := newTestApp(t)
	payload := []byte("hello-video")
	uri := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(payload)

	pv := a.SavePastedVideo("conv1", uri, "clip.mp4")
	if pv.Error != "" {
		t.Fatalf("不应失败: %s", pv.Error)
	}
	data, err := os.ReadFile(pv.Path)
	if err != nil {
		t.Fatalf("读回文件失败: %v", err)
	}
	if string(data) != string(payload) {
		t.Fatalf("文件内容不符: %q", string(data))
	}
	if filepath.Ext(pv.Path) != ".mp4" {
		t.Fatalf("扩展名应保留 .mp4,实际 %q", pv.Path)
	}
	attDir, derr := attachmentDir("conv1")
	if derr != nil {
		t.Fatalf("attachmentDir: %v", derr)
	}
	if dir := filepath.Dir(pv.Path); dir != attDir {
		t.Fatalf("应落在对话附件目录 %q 下,实际 %q", attDir, dir)
	}

	// 名字缺失时给「粘贴视频」默认名(仍带扩展名)
	unnamed := a.SavePastedVideo("conv1", uri, "")
	if unnamed.Error != "" {
		t.Fatalf("无名字不应失败: %s", unnamed.Error)
	}
	if !strings.HasSuffix(unnamed.Path, ".mp4") || !strings.Contains(unnamed.Name, "粘贴视频") {
		t.Fatalf("默认名不对: name=%q path=%q", unnamed.Name, unnamed.Path)
	}

	bad := a.SavePastedVideo("conv1", "data:text/plain;base64,Zm9v", "a.txt")
	if bad.Error == "" {
		t.Fatal("非视频应返回 Error")
	}
}
