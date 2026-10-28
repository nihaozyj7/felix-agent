package video

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestPipelineSmoke 跑一遍真实 ffmpeg 管线(抽帧 → 合成 → 转码)。
// 机器上没有 ffmpeg 时跳过:视频处理是可选能力,不该让单元测试在无 ffmpeg 环境下失败。
func TestPipelineSmoke(t *testing.T) {
	if _, err := resolveTool("", "ffmpeg"); err != nil {
		t.Skip("未安装 ffmpeg,跳过视频管线冒烟测试")
	}
	tool, err := NewTool("")
	if err != nil {
		t.Skipf("ffmpeg 不可用:%v", err)
	}
	ctx := context.Background()
	dir := t.TempDir()

	// 用 lavfi 造一段 1 秒、640×480 的测试视频
	src := filepath.Join(dir, "src.mp4")
	if err := run(ctx, tool.FFmpeg, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=640x480:rate=10:duration=1",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", src); err != nil {
		t.Fatalf("生成测试视频失败:%v", err)
	}

	frames, w, h, err := tool.ExtractFrames(ctx, src, filepath.Join(dir, "frames"), 4)
	if err != nil {
		t.Fatalf("抽帧失败:%v", err)
	}
	if len(frames) == 0 {
		t.Fatal("未抽出帧")
	}
	if w > MaxHeight && h > MaxHeight {
		t.Fatalf("抽帧尺寸 %d×%d 超过 %d", w, h, MaxHeight)
	}

	out := filepath.Join(dir, "out.mp4")
	if err := tool.ComposeImages(ctx, frames, out, 0.25); err != nil {
		t.Fatalf("合成失败:%v", err)
	}
	if info, err := os.Stat(out); err != nil || info.Size() == 0 {
		t.Fatalf("合成产物为空:%v", err)
	}

	norm := filepath.Join(dir, "norm.mp4")
	if err := tool.NormalizeVideo(ctx, src, norm, 2); err != nil {
		t.Fatalf("转码失败:%v", err)
	}
	if uri, err := DataURI(norm); err != nil || len(uri) < 100 {
		t.Fatalf("data URI 异常:%v", err)
	}
}
