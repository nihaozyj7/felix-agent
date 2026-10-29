package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// TestHandleDroppedPaths 拖放分流:图片进附件、目录与其它文件转路径、异常路径报错。
func TestHandleDroppedPaths(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir()) // 附件目录落在临时区
	a := newTestApp(t)
	dir := t.TempDir()

	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, []byte("\x89PNG\r\n\x1a\nfake"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "folder")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(txt, []byte("# hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "ghost.txt")

	res := a.HandleDroppedPaths("conv1", []string{img, sub, txt, missing, img, "  "})

	attDir, derr := attachmentDir("conv1")
	if derr != nil {
		t.Fatalf("attachmentDir: %v", derr)
	}
	if len(res.Images) != 1 || filepath.Dir(res.Images[0].Path) != attDir {
		t.Fatalf("图片应作为附件(在对话附件目录内)且只出现一次,实际 %+v (dir=%q)", res.Images, attDir)
	}
	if res.Images[0].DataURI == "" {
		t.Fatalf("图片应带预览 data URI,实际 %+v", res.Images[0])
	}
	if len(res.Paths) != 2 || res.Paths[0] != sub || res.Paths[1] != txt {
		t.Fatalf("目录与普通文件应作为路径返回,实际 %v", res.Paths)
	}
	if len(res.Errors) != 1 {
		t.Fatalf("不存在的路径应报一条错误,实际 %v", res.Errors)
	}
	// 结构化 Files:目录与非媒体文件都要在这里,并标出 IsDir
	if len(res.Files) != 2 {
		t.Fatalf("目录与普通文件应进结构化 Files,实际 %+v", res.Files)
	}
	if res.Files[0].Path != sub || !res.Files[0].IsDir || res.Files[0].Name != "folder" {
		t.Fatalf("目录条目不符: %+v", res.Files[0])
	}
	if res.Files[1].Path != txt || res.Files[1].IsDir || res.Files[1].Name != "notes.md" {
		t.Fatalf("文件条目不符: %+v", res.Files[1])
	}
}

// TestHandleDroppedPathsLimit 拖入条目超过上限时截断并提示。
func TestHandleDroppedPathsLimit(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir()) // 附件目录落在临时区
	a := newTestApp(t)
	dir := t.TempDir()
	paths := make([]string, 0, maxDropItems+5)
	for i := 0; i < maxDropItems+5; i++ {
		paths = append(paths, filepath.Join(dir, "f"+strconv.Itoa(i)+".txt"))
	}
	res := a.HandleDroppedPaths("conv1", paths)
	if len(res.Paths)+len(res.Images) > maxDropItems {
		t.Fatalf("处理条目不应超过上限 %d,实际 %d", maxDropItems, len(res.Paths)+len(res.Images))
	}
	if len(res.Errors) == 0 {
		t.Fatal("超过上限应有提示")
	}
}

// TestHandleDroppedPathsVideo 拖放视频:进视频附件(路径/名字正确),探测失败不影响附件本身,
// 其它文件仍按路径返回。
func TestHandleDroppedPathsVideo(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir()) // 附件目录落在临时区
	a := newTestApp(t)
	dir := t.TempDir()
	// 内容不是真视频:探测时长/缩略图会失败,但附件仍应被接收
	clip := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(clip, []byte("fake-video"), 0o644); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(txt, []byte("# hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := a.HandleDroppedPaths("conv1", []string{clip, clip, txt})
	attDir, derr := attachmentDir("conv1")
	if derr != nil {
		t.Fatalf("attachmentDir: %v", derr)
	}
	if len(res.Videos) != 1 || filepath.Dir(res.Videos[0].Path) != attDir {
		t.Fatalf("视频应作为视频附件(在对话附件目录内)且只出现一次,实际 %+v (dir=%q)", res.Videos, attDir)
	}
	if res.Videos[0].Name != "clip.mp4" {
		t.Fatalf("视频名不对:%+v", res.Videos[0])
	}
	if len(res.Images) != 0 {
		t.Fatalf("视频不应进图片附件,实际 %+v", res.Images)
	}
	if len(res.Paths) != 1 || res.Paths[0] != txt {
		t.Fatalf("其它文件仍应作为路径返回,实际 %v", res.Paths)
	}
}

// TestIsVideoPath 视频扩展名判定(大小写不敏感,与文件对话框的过滤一致)。
func TestIsVideoPath(t *testing.T) {
	cases := map[string]bool{
		"a.mp4": true, "b.MOV": true, "c.mkv": true, "d.webm": true, "e.avi": true,
		"f.flv": true, "g.m4v": true, "h.txt": false, "i.png": false, "j": false,
	}
	for name, want := range cases {
		if got := isVideoPath(name); got != want {
			t.Errorf("isVideoPath(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestIsImagePath 扩展名判定(大小写不敏感)。
func TestIsImagePath(t *testing.T) {
	cases := map[string]bool{
		"a.png": true, "b.JPG": true, "c.jpeg": true, "d.gif": true, "e.webp": true,
		"f.bmp": true, "g.txt": false, "h": false, "i.webm": false,
	}
	for name, want := range cases {
		if got := isImagePath(name); got != want {
			t.Errorf("isImagePath(%q) = %v, want %v", name, got, want)
		}
	}
}
