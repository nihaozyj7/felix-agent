package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// writeTestGIF 生成 frames 帧的测试 GIF 并写入 dir/name,返回绝对路径。
func writeTestGIF(t *testing.T, dir, name string, frames int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, makeGIF(t, 6, 6, frames), 0o644); err != nil {
		t.Fatalf("写测试 GIF 失败:%v", err)
	}
	return path
}

// TestDetachAnimatedGIFs 校验多帧 GIF 被从图片链路摘出、改挂视频链路,
// 单帧 GIF 与普通图片仍走图片链路(不被误分流)。
func TestDetachAnimatedGIFs(t *testing.T) {
	dir := t.TempDir()
	anim := writeTestGIF(t, dir, "anim.gif", 4)
	still := writeTestGIF(t, dir, "still.gif", 1)
	png := writeTestPNG(t, dir, "pic.png", 20, 20)

	req := &agent.StreamRequest{
		Images: []agent.ImageInput{
			{Path: anim, Name: "anim.gif"},
			{Path: still, Name: "still.gif"},
			{Path: png, Name: "pic.png"},
		},
	}
	kept := detachAnimatedGIFs(req)

	if len(kept) != 2 {
		t.Fatalf("保留的图片数 = %d,期望 2(单帧 gif + png)", len(kept))
	}
	for _, img := range kept {
		if img.Name == "anim.gif" {
			t.Fatal("多帧 GIF 不应留在图片列表里")
		}
	}
	if len(req.Videos) != 1 || req.Videos[0].Name != "anim.gif" || req.Videos[0].Path != anim {
		t.Fatalf("视频列表 = %+v,期望只含 anim.gif", req.Videos)
	}
}

// TestPrepareImagesRoutesAnimatedGIFToVideo 校验端到端分流:动图不会进图片链路(那会只剩
// 首帧),而是改挂视频列表;普通图片只发路径。
func TestPrepareImagesRoutesAnimatedGIFToVideo(t *testing.T) {
	dir := t.TempDir()
	anim := writeTestGIF(t, dir, "anim.gif", 3)
	png := writeTestPNG(t, dir, "pic.png", 20, 20)

	req := &agent.StreamRequest{
		Images: []agent.ImageInput{
			{Path: anim, Name: "anim.gif"},
			{Path: png, Name: "pic.png"},
		},
	}
	a := &App{}
	a.prepareImages(req)
	attachAttachmentPrefix(req)

	if len(req.VisionImages) != 0 {
		t.Fatalf("图片不应再直发 vision,VisionImages = %d 张", len(req.VisionImages))
	}
	if !strings.Contains(req.Prompt, "pic.png") {
		t.Fatalf("普通图片应以路径出现在 Prompt 中,实际 %q", req.Prompt)
	}
	if len(req.Videos) != 1 || req.Videos[0].Name != "anim.gif" {
		t.Fatalf("视频列表 = %+v,期望含 anim.gif", req.Videos)
	}
	// 动图只以路径形式出现在清单里(不再附加任何「这是动图、请用 view_video」的说明:
	// 怎么查看由模型判断,工具自身会拒绝把多帧 GIF 当静态图处理)
	if !strings.Contains(req.Prompt, "anim.gif") {
		t.Errorf("动图应出现在清单中, Prompt = %q", req.Prompt)
	}
	if strings.Contains(req.Prompt, "动图") {
		t.Errorf("清单不应再带动图说明, Prompt = %q", req.Prompt)
	}
}

// TestPrepareImagesAnimatedGIFOnly 校验只有动图时不误入图片链路(不拼图片文本)。
func TestPrepareImagesAnimatedGIFOnly(t *testing.T) {
	dir := t.TempDir()
	anim := writeTestGIF(t, dir, "only.gif", 2)

	req := &agent.StreamRequest{Images: []agent.ImageInput{{Path: anim, Name: "only.gif"}}}
	a := &App{}
	a.prepareImages(req)

	if len(req.VisionImages) != 0 {
		t.Fatalf("VisionImages 数量 = %d,期望 0", len(req.VisionImages))
	}
	if len(req.Videos) != 1 {
		t.Fatalf("视频列表 = %+v,期望含该动图", req.Videos)
	}
	if req.Prompt != "" {
		t.Errorf("只有动图时 prepareImages 不应改 Prompt(交由 prepareVideos 处理),实际 = %q", req.Prompt)
	}
}
