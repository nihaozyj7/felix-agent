package main

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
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

// prepareVideos 在进入引擎前预处理本次请求附带的视频。
//
// 只发路径、不预先解析、也不按条数截断:视频以路径文本随消息交给模型,
// 要不要看、看哪段、用什么描述词调用 view_video 全由模型判断。不解析也就不烧视觉
// token,而「单轮最多看几个」是 view_video 工具自己的预算(agent.MaxAttachedVideos),
// 与消息里能附几个路径无关。
func (a *App) prepareVideos(req *agent.StreamRequest) {
	// 目前无需任何处理:保留函数是为了统一 prepare 管线,并把上述语义记在代码里。
}
