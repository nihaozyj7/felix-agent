package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
	"felix/video"
)

// makeTestVideo 用 ffmpeg 造一段测试视频;ffmpeg 不可用时报错(调用方 skip)。
func makeTestVideo(t *testing.T, path string) error {
	t.Helper()
	tool, err := video.NewTool("")
	if err != nil {
		return err
	}
	cmd := exec.Command(tool.FFmpeg, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=1",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", path)
	return cmd.Run()
}

// TestPrepareVideosFallback 模型不支持视频:视频被复制到临时目录,路径以文本拼进 prompt。
func TestPrepareVideosFallback(t *testing.T) {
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
	app.prepareVideos(&req, Settings{VideoModels: []string{"other"}}, "m1")
	if len(req.VisionVideos) != 0 {
		t.Fatalf("不支持视频时不应填 VisionVideos,实际 %d", len(req.VisionVideos))
	}
	if !strings.Contains(req.Prompt, "clip.mp4") {
		t.Fatalf("降级提示应提到视频名:%s", req.Prompt)
	}
	if !strings.Contains(req.Prompt, "view_video") {
		t.Fatalf("降级提示应引导调用 view_video:%s", req.Prompt)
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

// TestPrepareVideosVision 模型支持视频:视频被压到 480P 后填入 VisionVideos(需要 ffmpeg)。
func TestPrepareVideosVision(t *testing.T) {
	if _, err := video.NewTool(""); err != nil {
		t.Skip("未安装 ffmpeg,跳过视频直发测试")
	}
	ws := t.TempDir()
	src := filepath.Join(ws, "clip.mp4")
	if err := makeTestVideo(t, src); err != nil {
		t.Skipf("生成测试视频失败:%v", err)
	}
	app := &App{}
	req := agent.StreamRequest{
		ConvId: "test-conv",
		Prompt: "看看这个",
		Videos: []agent.VideoInput{{Path: src, Name: "clip.mp4"}},
	}
	app.prepareVideos(&req, Settings{VideoModels: []string{"m1"}, VideoFps: 2}, "m1")
	if len(req.VisionVideos) != 1 {
		t.Fatalf("应填入 1 个视频,实际 %d(prompt=%s)", len(req.VisionVideos), req.Prompt)
	}
	if !strings.HasPrefix(req.VisionVideos[0].DataURI, "data:video/mp4;base64,") {
		t.Fatalf("视频 data URI 前缀不对:%s", req.VisionVideos[0].DataURI[:30])
	}
	if req.VisionVideos[0].FPS != 2 {
		t.Fatalf("帧率未带上:%+v", req.VisionVideos[0])
	}
}
