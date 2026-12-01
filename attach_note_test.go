package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// TestAttachNoteFormat 校验附件清单的最终形态:用户原话在前,后面紧跟一个纯路径代码块,
// 不含任何「怎么用这些路径」的指导语。
func TestAttachNoteFormat(t *testing.T) {
	// 断言的是**出厂嵌入**的模板文案;用户目录下若有同名覆盖文件会顶掉默认模板,
	// 因此把 %AppData% 指到临时目录(否则本机覆盖会让用例假红)。
	t.Setenv("APPDATA", t.TempDir())
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(file, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := &agent.StreamRequest{
		Prompt: "这个文件讲了什么",
		Files:  []agent.FileInput{{Path: file, Name: "notes.md"}},
	}
	attachAttachmentPrefix(req)

	// 结构断言:用户原话在最前 → 空行 → 路径清单代码块。
	// 不绑定清单标题的文案(attach_note 是可编辑片段,上一版按文案断言,提示词一改就假红)。
	if !strings.HasPrefix(req.Prompt, "这个文件讲了什么\n") {
		t.Fatalf("用户原话应在最前\n%q", req.Prompt)
	}
	if !strings.Contains(req.Prompt, "```\n"+file+"\n```") {
		t.Fatalf("路径应包在代码块中\n%q", req.Prompt)
	}
	// 否定项:不得出现任何工具/技术说明
	for _, bad := range []string{"已复制", "view_image", "view_video", "用 ls", "用 read", "不要只写"} {
		if strings.Contains(req.Prompt, bad) {
			t.Fatalf("提示词不应包含 %q:%s", bad, req.Prompt)
		}
	}
}

// TestAttachNoteDirSuffixAndMissing 校验文件夹路径带尾反斜杠、已不存在的路径被丢弃。
func TestAttachNoteDirSuffixAndMissing(t *testing.T) {
	dir := t.TempDir()
	req := &agent.StreamRequest{
		Prompt: "看看",
		Files: []agent.FileInput{
			{Path: dir, IsDir: true},
			{Path: filepath.Join(dir, "gone.txt")},
		},
	}
	paths := attachPaths(req)
	if len(paths) != 1 {
		t.Fatalf("应只保留存在的路径,got %v", paths)
	}
	if !strings.HasSuffix(paths[0], `\`) {
		t.Fatalf("文件夹路径应以反斜杠结尾,got %q", paths[0])
	}
}

// TestAttachNoteNoLimitOnImages 校验图片/视频不再按条数截断:它们只是路径,没有预算压力。
func TestAttachNoteNoLimitOnImages(t *testing.T) {
	dir := t.TempDir()
	var imgs []agent.ImageInput
	var vids []agent.VideoInput
	for i := 0; i < 10; i++ {
		p := filepath.Join(dir, "img"+string(rune('a'+i))+".png")
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		imgs = append(imgs, agent.ImageInput{Path: p})
		vp := filepath.Join(dir, "v"+string(rune('a'+i))+".mp4")
		if err := os.WriteFile(vp, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		vids = append(vids, agent.VideoInput{Path: vp})
	}
	req := &agent.StreamRequest{Prompt: "看看这些", Images: imgs, Videos: vids}
	(&App{}).prepareImages(req)
	(&App{}).prepareVideos(req)
	attachAttachmentPrefix(req)

	for _, p := range append([]string{}, append(pathsOfImages(req.Images), pathsOfVideos(req.Videos)...)...) {
		if !strings.Contains(req.Prompt, p) {
			t.Fatalf("路径 %s 未出现在清单中:%s", p, req.Prompt)
		}
	}
	if strings.Contains(req.Prompt, "已忽略") {
		t.Fatalf("不应再出现截断说明:%s", req.Prompt)
	}
}

func pathsOfImages(in []agent.ImageInput) []string {
	out := make([]string, 0, len(in))
	for _, i := range in {
		out = append(out, i.Path)
	}
	return out
}

func pathsOfVideos(in []agent.VideoInput) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		out = append(out, v.Path)
	}
	return out
}
