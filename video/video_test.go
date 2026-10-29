package video

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFitSize 校验尺寸等比缩放:超 480 高时缩到 480,宽高都取偶数。
func TestFitSize(t *testing.T) {
	cases := []struct {
		w, h, wantW, wantH int
	}{
		{1920, 1080, 854, 480}, // 16:9 → 853.3 取偶 854
		{640, 360, 640, 360},   // 本来就在 480P 内
		{100, 401, 100, 400},   // 高在 480 内,只把奇数高取偶
		{0, 0, 0, 0},           // 无效尺寸
	}
	for _, c := range cases {
		w, h := fitSize(c.w, c.h, MaxHeight)
		if w != c.wantW || h != c.wantH {
			t.Fatalf("fitSize(%d,%d) = %d×%d, 期望 %d×%d", c.w, c.h, w, h, c.wantW, c.wantH)
		}
		if w%2 != 0 || h%2 != 0 {
			t.Fatalf("fitSize(%d,%d) 结果 %d×%d 不是偶数", c.w, c.h, w, h)
		}
	}
}

// TestFormatFps 校验帧率文本化去掉多余小数。
func TestFormatFps(t *testing.T) {
	cases := map[float64]string{2: "2", 0.5: "0.5", 1.5: "1.5", 0.1: "0.1"}
	for in, want := range cases {
		if got := formatFps(in); got != want {
			t.Fatalf("formatFps(%v) = %q, 期望 %q", in, got, want)
		}
	}
}

// TestNewToolFileHint 校验「ffmpeg 路径填的是文件」时,ffprobe 从同目录解析,
// 而不是把 ffmpeg.exe 当成 ffprobe 用(否则 Probe 必然失败)。
func TestNewToolFileHint(t *testing.T) {
	dir := t.TempDir()
	ffmpeg := filepath.Join(dir, "ffmpeg"+exeSuffix())
	ffprobe := filepath.Join(dir, "ffprobe"+exeSuffix())
	for _, p := range []string{ffmpeg, ffprobe} {
		if err := os.WriteFile(p, []byte("fake"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tool, err := NewTool(ffmpeg)
	if err != nil {
		t.Fatalf("以文件为 hint 应成功:%v", err)
	}
	if tool.FFmpeg != ffmpeg {
		t.Fatalf("FFmpeg = %q, 期望 %q", tool.FFmpeg, ffmpeg)
	}
	if tool.FFprobe != ffprobe {
		t.Fatalf("FFprobe = %q, 期望同目录的 %q", tool.FFprobe, ffprobe)
	}

	// 同目录没有 ffprobe:FFprobe 留空(降级),但 ffmpeg 仍可用
	if err := os.Remove(ffprobe); err != nil {
		t.Fatal(err)
	}
	tool, err = NewTool(ffmpeg)
	if err != nil {
		t.Fatalf("仅缺 ffprobe 时不应整体失败:%v", err)
	}
	if tool.FFmpeg != ffmpeg || tool.FFprobe != "" {
		t.Fatalf("缺 ffprobe 时应留空,实际 FFmpeg=%q FFprobe=%q", tool.FFmpeg, tool.FFprobe)
	}

	// hint 自身就是 ffprobe:按名字兜底命中
	if err := os.WriteFile(ffprobe, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p, err := resolveTool(ffprobe, "ffprobe"); err != nil || p != ffprobe {
		t.Fatalf("resolveTool(ffprobe.exe, ffprobe) = %q, %v", p, err)
	}
}

// TestNormalizeArgsDurationCap 校验转码命令带 -t 截断(单次视频不超过 MaxDurationSec 秒)。
func TestNormalizeArgsDurationCap(t *testing.T) {
	args := normalizeArgs("in.mp4", "out.mp4", 2)
	idx := -1
	for i, a := range args {
		if a == "-t" {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(args) {
		t.Fatalf("转码命令缺少 -t 截断参数:%v", args)
	}
	if args[idx+1] != formatFps(float64(MaxDurationSec)) {
		t.Fatalf("-t 值 = %q, 期望 %q", args[idx+1], formatFps(float64(MaxDurationSec)))
	}
	// -t 必须在 -i 之后(输出侧截断),否则会把输入本身当限制选项
	iIdx := -1
	for i, a := range args {
		if a == "-i" {
			iIdx = i
		}
	}
	if iIdx < 0 || idx < iIdx {
		t.Fatalf("-t 应位于 -i 之后(输出侧):%v", args)
	}
}

// TestResolveToolInvalidHint 校验显式给出但无效的 ffmpeg 路径会报错(而不是静默回退)。
func TestResolveToolInvalidHint(t *testing.T) {
	if _, err := resolveTool(filepath.Join(t.TempDir(), "not-exist", "ffmpeg"), "ffmpeg"); err == nil {
		t.Fatal("无效路径应报错")
	}
}

// TestDataURILimits 校验 DataURI 的体积与目录检查。
func TestDataURILimits(t *testing.T) {
	dir := t.TempDir()
	if _, err := DataURI(dir); err == nil {
		t.Fatal("目录应报错")
	}
	// 小文件:正常产出 data URI 前缀
	p := filepath.Join(dir, "a.mp4")
	if err := os.WriteFile(p, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	uri, err := DataURI(p)
	if err != nil {
		t.Fatalf("小文件应成功:%v", err)
	}
	if !strings.HasPrefix(uri, "data:video/mp4;base64,") {
		t.Fatalf("data URI 前缀不对:%s", uri[:20])
	}
}

// TestComposeImagesEmpty 校验空图片序列直接报错。
func TestComposeImagesEmpty(t *testing.T) {
	tool := Tool{FFmpeg: "ffmpeg"}
	if err := tool.ComposeImages(context.Background(), nil, filepath.Join(t.TempDir(), "a.mp4"), 0.5); err == nil {
		t.Fatal("空图片序列应报错")
	}
}

// TestIsVideoExt 校验视频扩展名判定。
func TestIsVideoExt(t *testing.T) {
	for _, f := range []string{"a.mp4", "b.MOV", "c.mkv", "d.webm"} {
		if !IsVideoExt(f) {
			t.Fatalf("%s 应识别为视频", f)
		}
	}
	for _, f := range []string{"a.png", "b.txt", "c"} {
		if IsVideoExt(f) {
			t.Fatalf("%s 不应识别为视频", f)
		}
	}
}
