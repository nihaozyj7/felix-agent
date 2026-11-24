package video

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"

	// 注册图片解码器:合成视频前用 DecodeConfig 读首帧尺寸
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
)

/* ================= 合成:图片序列 / 视频 → mp4 =================
 *
 * 为什么要在这里合成:
 *   - 模型不该自己拼视频(要它写 ffmpeg 命令既慢又容易错)。工具内部接住
 *     「多张连续图片 + 帧间隔」,直接合成 mp4 交给视觉通道;
 *   - 视频源则统一「按目标帧率抽帧 → 压到 480P → 重编码」,既减小体积也让
 *     token 消耗可控。
 * 编码统一 H.264 + yuv420p(baseline),兼容性最好(浏览器、Edge、各家服务端都能解)。
 */

// ComposeImages 把一组图片按固定帧间隔合成 mp4(无声),返回输出路径。
// intervalSec 为「两张图片之间的时间间隔(秒)」,换算成帧率 1/intervalSec。
// 尺寸以首帧为准,等比缩放并补边到同一画布,避免不同尺寸的图片导致编码失败。
// 只合成前 MaxDurationSec 秒(帧数 × interval 超上限时截断,调用方需据此改写时长描述)。
func (t Tool) ComposeImages(ctx context.Context, images []string, outPath string, intervalSec float64) error {
	if len(images) == 0 {
		return fmt.Errorf("没有可合成的图片")
	}
	if intervalSec <= 0 {
		intervalSec = 1
	}
	fps := 1 / intervalSec
	if fps < 0.01 {
		fps = 0.01
	}
	// 目标画布:首帧尺寸夹到 480P
	f, err := os.Open(images[0])
	if err != nil {
		return fmt.Errorf("无法读取首帧 %s:%v", filepath.Base(images[0]), err)
	}
	cfg, _, cfgErr := image.DecodeConfig(f)
	_ = f.Close()
	w, h := 640, 480
	if cfgErr == nil {
		if fw, fh := fitSize(cfg.Width, cfg.Height, MaxHeight); fw > 0 {
			w, h = fw, fh
		}
	}
	// 统一尺寸:等比缩放居中补黑边
	vf := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black", w, h, w, h)
	args := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-framerate", formatFps(fps),
		"-i", filepath.Join(filepath.Dir(images[0]), "f_%05d.jpg"),
		"-vf", vf,
		"-t", formatFps(float64(MaxDurationSec)),
		"-c:v", "libx264", "-profile:v", "baseline", "-pix_fmt", "yuv420p",
		"-movflags", "+faststart",
		outPath,
	}
	if err := run(ctx, t.FFmpeg, args...); err != nil {
		return fmt.Errorf("合成视频失败:%v", err)
	}
	return nil
}

// ExtractStill 抽取一段视频的一帧作为静态图(宽度按 width 等比缩放),写到 outPath。
// 用于输入区缩略图:失败只是没有预览图,不影响附件本身。
func (t Tool) ExtractStill(ctx context.Context, src, outPath string, width int) error {
	if width <= 0 {
		width = 320
	}
	args := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-i", src,
		"-frames:v", "1",
		"-vf", fmt.Sprintf("scale=%d:-2", width),
		"-q:v", "4",
		outPath,
	}
	return run(ctx, t.FFmpeg, args...)
}

// NormalizeVideo 把视频按 fps 重新抽帧并压到 MaxHeight(480P)重编码,返回错误。
// 默认保留音轨(模型能听到声音,对判断动画/游戏场景有帮助);源无音轨时 ffmpeg 自动忽略。
// 只取前 MaxDurationSec 秒(超出会避免单条消息吃掉整个上下文窗口)。
func (t Tool) NormalizeVideo(ctx context.Context, src, outPath string, fps float64) error {
	if err := run(ctx, t.FFmpeg, normalizeArgs(src, outPath, fps)...); err != nil {
		return fmt.Errorf("转码失败:%v", err)
	}
	return nil
}

// normalizeArgs 拼 NormalizeVideo 的 ffmpeg 参数(抽出来便于单测断言 -t 截断)。
func normalizeArgs(src, outPath string, fps float64) []string {
	if fps <= 0 {
		fps = 2
	}
	scale := fmt.Sprintf("scale=-2:'min(%d,ih)'", MaxHeight)
	return []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-i", src,
		"-vf", fmt.Sprintf("fps=%s,%s", formatFps(fps), scale),
		"-t", formatFps(float64(MaxDurationSec)),
		"-c:v", "libx264", "-profile:v", "baseline", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "64k",
		"-movflags", "+faststart",
		outPath,
	}
}

// isVideoExt 常见视频扩展名(用于判断文件是不是视频)。
func isVideoExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v", ".mov", ".mkv", ".webm", ".avi", ".flv", ".wmv", ".ts", ".mpg", ".mpeg":
		return true
	}
	return false
}

// IsVideoExt 判断扩展名是否为常见视频格式(供宿主侧分派附件类型)。
func IsVideoExt(path string) bool { return isVideoExt(path) }
