package main

import (
	"path/filepath"
	"testing"
)

/* ================= 图片文件识别:read 的提示转向 ================= */

func TestImageFileNotice(t *testing.T) {
	pngHead := []byte("\x89PNG\r\n\x1a\nxxxx")
	cases := []struct {
		name string
		file string
		data []byte
		want bool
	}{
		{"PNG扩展名", "a.png", pngHead, true},
		{"JPEG大写扩展名", "b.JPG", []byte{0xFF, 0xD8, 0xFF, 0xE0}, true},
		{"WebP扩展名", "c.webp", []byte("RIFFxxxxWEBPVP8 "), true},
		{"无扩展名靠魔数", "shot", pngHead, true},
		{"文本文件", "d.txt", []byte("hello 世界"), false},
		{"无扩展名文本", "note", []byte("hello"), false},
	}
	for _, c := range cases {
		dir := t.TempDir()
		p := filepath.Join(dir, c.file)
		writeTestFile(t, p, c.data)
		if got := imageFileNotice(p); (got != "") != c.want {
			t.Errorf("%s: notice=%q, 期望有提示=%v", c.name, got, c.want)
		}
	}
}

func TestImageFileNoticeDirAndMissing(t *testing.T) {
	dir := t.TempDir()
	if got := imageFileNotice(dir); got != "" {
		t.Errorf("目录不应返回提示,得到 %q", got)
	}
	if got := imageFileNotice(filepath.Join(dir, "nope.png")); got != "" {
		t.Errorf("不存在的文件不应返回提示,得到 %q", got)
	}
}
