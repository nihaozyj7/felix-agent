package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"felix/agent"
	"felix/video"
)

/* ================= 视频附件:选择、预览与发送前预处理 =================
 *
 * 与图片附件(imageattach.go / attach_images.go)同构:
 *   - 输入区选择视频 → 返回本地路径 + 首帧缩略图(前端展示用);
 *   - 发送时不预先解析:复制到对话临时目录,把绝对路径以文本拼进 prompt,
 *     由模型自行决定是否调用 view_video(以及用什么描述词去看)。
 * 单轮视频条数与 agent.MaxAttachedVideos 同口径(视频比图片重,默认 1 条)。
 */

// videoExtensions 文件选择框允许的视频扩展名。
const videoExtensions = "*.mp4;*.m4v;*.mov;*.mkv;*.webm;*.avi;*.flv"

// thumbWidth 输入区缩略图宽度(首帧等比缩放后的宽度)。
const thumbWidth = 320

// PickedVideo 一次视频选择的结果(路径 + 首帧缩略图)。
type PickedVideo struct {
	Path        string  `json:"path"`        // 本地绝对路径(发送时宿主据此读文件)
	Name        string  `json:"name"`        // 文件名(展示用)
	Thumb       string  `json:"thumb"`       // 首帧缩略图 data URI(ffmpeg 不可用时为空)
	DurationSec float64 `json:"durationSec"` // 时长(秒;探测失败为 0)
	Error       string  `json:"error"`       // 该文件读取失败原因(空 = 成功)
}

// PickVideos 弹出文件选择框(多选视频),返回路径与首帧缩略图。
// 用户取消或读取全部失败时返回空列表;浏览器预览模式(无 runtime 上下文)返回 nil。
func (a *App) PickVideos() []PickedVideo {
	if a.ctx == nil {
		return nil
	}
	paths, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择视频",
		Filters: []runtime.FileFilter{{
			DisplayName: "视频文件",
			Pattern:     videoExtensions,
		}},
	})
	if err != nil || len(paths) == 0 {
		return nil
	}
	cfg := a.loadSettings()
	tool, toolErr := video.NewTool(cfg.FFmpegPath)
	out := make([]PickedVideo, 0, len(paths))
	for _, p := range paths {
		pv := PickedVideo{Path: p, Name: filepath.Base(p)}
		if info, err := os.Stat(p); err != nil {
			pv.Error = fmt.Sprintf("无法读取文件:%v", err)
		} else if info.IsDir() {
			pv.Error = "不是文件"
		} else if info.Size() > video.MaxSourceBytes {
			pv.Error = fmt.Sprintf("视频超过 %d MB 上限", video.MaxSourceBytes>>20)
		} else if toolErr == nil {
			if probed, perr := tool.Probe(a.ctx, p); perr == nil {
				pv.DurationSec = probed.Duration.Seconds()
			}
			pv.Thumb = videoThumbnail(tool, p)
		}
		out = append(out, pv)
	}
	return out
}

// videoThumbnail 抽首帧做缩略图(失败返回空串,不影响附件本身)。
func videoThumbnail(tool video.Tool, src string) string {
	dir, err := os.MkdirTemp("", "felix-thumb-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "thumb.jpg")
	if err := tool.ExtractStill(context.Background(), src, out, thumbWidth); err != nil {
		return ""
	}
	data, err := os.ReadFile(out)
	if err != nil || len(data) == 0 {
		return ""
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data)
}

// prepareVideos 在进入引擎前预处理本次请求附带的视频:
//   - 条数先截断到 agent.MaxAttachedVideos(超出的在 prompt 中注明);
//   - 一律不预先解析:视频复制到对话临时目录,路径以文本拼进 Prompt,
//     由模型自行判断要不要看视频、以及用什么描述词调用 view_video。
//
// 为什么不直发视觉通道:view_video 的描述词决定看视频的质量,用户手附视频时往往
// 只写「看看这个」,交给模型自拟问题远比固定模板强;不解析也就不会白烧视觉 token。
// (模型自身对视频原生的直连能力仍保留在 view_video 工具内部:支持视频的模型调用
//  该工具时会把视频附进本轮上下文,见 agent.AttachVideo。)
func (a *App) prepareVideos(req *agent.StreamRequest) {
	if len(req.Videos) == 0 {
		return
	}
	req.Videos, req.Prompt = limitRequestVideos(req.Videos, req.Prompt)
	req.Prompt = withVideoLinks(req.ConvId, req.Prompt, req.Videos)
}

// limitRequestVideos 把一条消息携带的视频截断到 agent.MaxAttachedVideos 条,并在 prompt 中注明。
func limitRequestVideos(videos []agent.VideoInput, prompt string) ([]agent.VideoInput, string) {
	limit := agent.MaxAttachedVideos
	if len(videos) <= limit {
		return videos, prompt
	}
	skipped := len(videos) - limit
	var sb strings.Builder
	sb.WriteString(prompt)
	if strings.TrimSpace(prompt) != "" {
		sb.WriteString("\n\n")
	}
	sb.WriteString(fmt.Sprintf("(本条消息附带了 %d 个视频,超过单轮 %d 个上限,只处理前 %d 个,其余 %d 个已忽略)",
		len(videos), limit, limit, skipped))
	return videos[:limit], sb.String()
}

// withVideoLinks 把视频复制到对话临时目录,返回在原 prompt 后拼接的路径说明。
// 说明句式来自可编辑片段 prompts/video_attach.md(变量 .Videos 为路径列表)。
func withVideoLinks(convId, prompt string, videos []agent.VideoInput) string {
	var lines strings.Builder
	for _, v := range videos {
		dst, err := copyVideoToTemp(convId, v.Path)
		if err != nil {
			lines.WriteString("- (读取失败:" + err.Error() + ") " + v.Name + "\n")
			continue
		}
		lines.WriteString("- " + dst + "\n")
	}
	note := promptText("video_attach", map[string]any{"Videos": strings.TrimRight(lines.String(), "\n")})
	var sb strings.Builder
	sb.WriteString(prompt)
	if strings.TrimSpace(prompt) != "" {
		sb.WriteString("\n\n")
	}
	sb.WriteString(note)
	return sb.String()
}

// copyVideoToTemp 把视频复制到对话临时目录(时间戳前缀避免同名覆盖),返回目标路径。
func copyVideoToTemp(convId, src string) (string, error) {
	dir, err := imageTempDir(convId)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	dst := filepath.Join(dir, fmt.Sprintf("%d_%s", time.Now().UnixNano(), filepath.Base(src)))
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return "", err
	}
	return dst, nil
}

// containsString 判断字符串切片是否包含指定值(设置里的模型列表判定)。
func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
