package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// TestPrepareVideosLinksOnly 手动附带的视频不预先解析、不直发视觉通道:
// 一律复制到对话临时目录,把路径文本拼进 prompt,由模型自行决定是否调 view_video。
// 与模型是否在 VideoModels 中无关(该判定已从附件链路移除)。
func TestPrepareVideosLinksOnly(t *testing.T) {
	ws := t.TempDir()
	src := filepath.Join(ws, "clip.mp4")
	if err := os.WriteFile(src, []byte("fake-video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	req := agent.StreamRequest{
		ConvId: "test-conv",
		Prompt: "看看这个",
		Videos: []agent.VideoInput{{Path: src, Name: "clip.mp4"}},
	}
	app.prepareVideos(&req)
	if len(req.VisionVideos) != 0 {
		t.Fatalf("手动附件不应直发视觉通道,实际填了 %d 个", len(req.VisionVideos))
	}
	if !strings.Contains(req.Prompt, "看看这个") {
		t.Fatalf("原问题应保留:%s", req.Prompt)
	}
	if !strings.Contains(req.Prompt, "clip.mp4") {
		t.Fatalf("提示应提到视频名(临时目录里的副本):%s", req.Prompt)
	}
	if !strings.Contains(req.Prompt, "view_video") {
		t.Fatalf("提示应引导按需调用 view_video:%s", req.Prompt)
	}
}

// TestLimitRequestVideos 超上限的视频被截断并在 prompt 中注明。
func TestLimitRequestVideos(t *testing.T) {
	var list []agent.VideoInput
	for i := 0; i < agent.MaxAttachedVideos+2; i++ {
		list = append(list, agent.VideoInput{Path: "v.mp4", Name: "v.mp4"})
	}
	got, prompt := limitRequestVideos(list, "hi")
	if len(got) != agent.MaxAttachedVideos {
		t.Fatalf("截断后 = %d, 期望 %d", len(got), agent.MaxAttachedVideos)
	}
	if !strings.Contains(prompt, "上限") {
		t.Fatalf("应在 prompt 里注明被忽略的视频:%s", prompt)
	}
}
