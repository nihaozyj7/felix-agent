package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// TestPrepareVideosLinksOnly 手动附带的视频不预先解析、不直发视觉通道:
// 只把原路径文本拼进清单,由模型自行决定是否调 view_video。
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
	attachAttachmentPrefix(&req)
	if len(req.VisionVideos) != 0 {
		t.Fatalf("手动附件不应直发视觉通道,实际填了 %d 个", len(req.VisionVideos))
	}
	if !strings.HasPrefix(req.Prompt, "看看这个") {
		t.Fatalf("用户原话应在前:%s", req.Prompt)
	}
	if !strings.Contains(req.Prompt, src) {
		t.Fatalf("提示应含附件原路径 %q:%s", src, req.Prompt)
	}
}
