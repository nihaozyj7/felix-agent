package video

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

/* ================= 抽帧:视频 → 图片序列 =================
 *
 * 两条用途:
 *   1) 模型支持视频 → 抽帧只是为了「按目标帧率合成一个更小更省 token 的视频」;
 *   2) 模型只支持图片(或视频代看模型不可用)→ 直接把抽出的帧当多张图送进上下文。
 * 帧统一压到 MaxHeight(480P)以内、导出 JPEG(体积小,画质足够看懂画面)。
 */

// ExtractFrames 按 fps 从视频抽帧到 outDir,返回抽出的图片路径(按时间排序)。
// width/height 为抽帧实际尺寸(≤ MaxHeight)。
func (t Tool) ExtractFrames(ctx context.Context, src, outDir string, fps float64) (files []string, width, height int, err error) {
	if fps <= 0 {
		return nil, 0, 0, fmt.Errorf("抽帧帧率必须大于 0")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, 0, 0, err
	}
	// 优先用 ffprobe 拿真实尺寸,算出整数缩放比(比 filter 表达式可靠);
	// 拿不到就退回 ffmpeg 的表达式缩放(高度夹到 maxHeight)。
	scale := fmt.Sprintf("scale=-2:'min(%d,ih)'", MaxHeight)
	if info, perr := t.Probe(ctx, src); perr == nil {
		if w, h := fitSize(info.Width, info.Height, MaxHeight); w > 0 {
			scale = fmt.Sprintf("scale=%d:%d", w, h)
			width, height = w, h
		}
	}
	pattern := filepath.Join(outDir, "f_%05d.jpg")
	args := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-i", src,
		"-vf", fmt.Sprintf("fps=%s,%s", formatFps(fps), scale),
		"-q:v", "3",
		pattern,
	}
	if err := run(ctx, t.FFmpeg, args...); err != nil {
		return nil, 0, 0, fmt.Errorf("抽帧失败:%v", err)
	}
	files, err = listFrames(outDir)
	if err != nil {
		return nil, 0, 0, err
	}
	if len(files) == 0 {
		return nil, 0, 0, fmt.Errorf("未抽出任何帧(视频可能全是黑帧或时长为 0)")
	}
	return files, width, height, nil
}

// listFrames 列出目录中的抽帧文件并按文件名排序(ffmpeg 用递增序号命名,等价时间序)。
func listFrames(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".jpg") {
			continue
		}
		files = append(files, filepath.Join(dir, e.Name()))
	}
	sort.Strings(files)
	return files, nil
}

// formatFps 帧率格式化:去掉多余小数(2 → "2",0.5 → "0.5")。
func formatFps(fps float64) string {
	s := fmt.Sprintf("%.3f", fps)
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}
