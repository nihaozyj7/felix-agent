package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"felix/agent"
	"felix/video"
)

/* ================= 视频附件:预览与发送前预处理 =================
 *
 * 与图片附件(imageattach.go)同构:
 *   - 输入区添加视频(统一走 attachpick.go 的 PickAttachments) → 返回本地路径 + 首帧缩略图;
 *   - 发送时不预先解析:复制到对话临时目录,把绝对路径以文本拼进 prompt,
 *     由模型自行决定是否调用 view_video(以及用什么描述词去看)。
 * 单轮视频条数与 agent.MaxAttachedVideos 同口径(视频比图片重,默认 1 条)。
 */

// videoExtensions 文件选择框允许的视频扩展名。
const videoExtensions = "*.mp4;*.m4v;*.mov;*.mkv;*.webm;*.avi;*.flv"

// thumbWidth 输入区缩略图宽度(首帧等比缩放后的宽度)。
const thumbWidth = 320

// videoProbeTimeout 拖放/粘贴视频时「探测元信息 + 抽首帧缩略图」的超时预算。
// 这两步不是工具调用(没有引擎的工具超时),ffmpeg 遇到损坏/超大文件卡住时会让
// Wails 绑定永不返回,前端附件流程直接挂死;给明确预算,超时就当没有时长/缩略图。
const videoProbeTimeout = 30 * time.Second

// videoProbeContext 探测与缩略图用的带超时上下文。
func videoProbeContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), videoProbeTimeout)
}

// PickedVideo 一次视频选择的结果(路径 + 首帧缩略图)。
type PickedVideo struct {
	Path        string  `json:"path"`        // 本地绝对路径(发送时宿主据此读文件)
	Name        string  `json:"name"`        // 文件名(展示用)
	Thumb       string  `json:"thumb"`       // 首帧缩略图 data URI(ffmpeg 不可用时为空)
	DurationSec float64 `json:"durationSec"` // 时长(秒;探测失败为 0)
	Error       string  `json:"error"`       // 该文件读取失败原因(空 = 成功)
}

// videoThumbnail 抽首帧做缩略图(失败返回空串,不影响附件本身)。
func videoThumbnail(tool video.Tool, src string) string {
	dir, err := os.MkdirTemp("", "felix-thumb-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "thumb.jpg")
	ctx, cancel := videoProbeContext()
	defer cancel()
	if err := tool.ExtractStill(ctx, src, out, thumbWidth); err != nil {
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
	req.Prompt = withAnimatedGIFNote(req.Prompt, req.Videos)
}

// withAnimatedGIFNote 列表里含 GIF 动图时补一段说明(片段 prompts/video_attach_gif.md)。
//
// 动图是被 prepareImages 从图片链路转到视频链路的,模型按路径只能看出扩展名是 .gif,
// 极易当成静态图片用 view_image 读首帧——那正是我们要避免的老毛病。因此必须明说
// 「这是多帧动图、已按视频处理、请 view_video 抽帧」。
func withAnimatedGIFNote(prompt string, videos []agent.VideoInput) string {
	var names []string
	for _, v := range videos {
		if isAnimatedGIF(v.Path) {
			names = append(names, filepath.Base(v.Path))
		}
	}
	if len(names) == 0 {
		return prompt
	}
	note := promptText("video_attach_gif", map[string]any{"GIFs": strings.Join(names, "、")})
	var sb strings.Builder
	sb.WriteString(prompt)
	if strings.TrimSpace(prompt) != "" {
		sb.WriteString("\n\n")
	}
	sb.WriteString(note)
	return sb.String()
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
			fmt.Fprintf(&lines, "- (读取失败:%s) %s\n", err, v.Name)
			continue
		}
		fmt.Fprintf(&lines, "- %s\n", dst)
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
