package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"felix/video"
)

/* ================= 剪贴板粘贴视频 =================
 *
 * 用户在输入区 Ctrl+V 粘贴一段视频(从资源管理器复制的文件、或某些截图/录屏工具
 * 放进剪贴板的视频),WebView 里只有 Blob/base64,没有本地路径,而发送侧
 * (agent.VideoInput)需要真实文件路径。这里把 data URI 落盘到与粘贴图片相同的
 * 对话附件目录(%AppData%\Felix\attachments\<对话id>\),再按 PickedVideo 返回,
 * 与文件选择、拖放得到的视频附件同构(首帧缩略图 + 时长)。
 */

// SavePastedVideo 把剪贴板视频(data URI)写成该对话的附件文件,返回附件信息。
// 失败时返回的 PickedVideo.Error 非空(前端按普通附件错误提示处理)。
func (a *App) SavePastedVideo(convId, dataURI, name string) PickedVideo {
	out := PickedVideo{Name: name}
	data, ext, err := decodeVideoDataURI(dataURI, name)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	if len(data) > video.MaxSourceBytes {
		out.Error = fmt.Sprintf("视频超过 %d MB 上限", video.MaxSourceBytes>>20)
		return out
	}
	dir, err := attachmentDir(convId) // 与粘贴图片共用对话附件目录
	if err != nil {
		out.Error = "无法创建附件目录:" + err.Error()
		return out
	}
	base := pastedFileName(strings.TrimSpace(name), ext)
	if strings.TrimSpace(name) == "" {
		base = pastedFileName("粘贴视频", ext)
	}
	dst := uniqueFilePath(dir, base)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		out.Error = "写入失败:" + err.Error()
		return out
	}
	out.Path = dst
	out.Name = base
	// 时长与首帧缩略图(ffmpeg 不可用时留空,不影响附件本身)
	if tool, terr := video.NewTool(a.loadSettings().FFmpegPath); terr == nil {
		// 与拖放同口径:探测/抽帧都带超时,避免 ffmpeg 卡住时粘贴流程永不返回
		probeCtx, cancel := videoProbeContext()
		if probed, perr := tool.Probe(probeCtx, dst); perr == nil {
			out.DurationSec = probed.Duration.Seconds()
		}
		cancel()
		out.Thumb = videoThumbnail(tool, dst)
	}
	return out
}

// decodeVideoDataURI 解析粘贴内容:支持标准 data URI(data:video/*;base64,...),
// 也容忍前端只给出裸 base64(此时按文件名猜扩展名)。返回字节内容与推荐扩展名。
func decodeVideoDataURI(data, name string) ([]byte, string, error) {
	s := strings.TrimSpace(data)
	ext := videoExtForName(name)
	if !strings.HasPrefix(s, "data:") {
		raw, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return nil, "", fmt.Errorf("视频解码失败")
		}
		if len(raw) == 0 {
			return nil, "", fmt.Errorf("视频内容为空")
		}
		return raw, ext, nil
	}
	meta, payload, ok := strings.Cut(s[len("data:"):], ",")
	if !ok {
		return nil, "", fmt.Errorf("data URI 格式不正确")
	}
	mimeType, isBase64 := strings.CutSuffix(meta, ";base64")
	if !isBase64 {
		return nil, "", fmt.Errorf("仅支持 base64 编码的视频")
	}
	if !strings.HasPrefix(mimeType, "video/") && !strings.Contains(mimeType, "octet-stream") {
		return nil, "", fmt.Errorf("不是视频类型:%s", mimeType)
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return nil, "", fmt.Errorf("视频解码失败")
	}
	if len(raw) == 0 {
		return nil, "", fmt.Errorf("视频内容为空")
	}
	if e := videoExtForMime(mimeType); e != "" {
		ext = e
	}
	return raw, ext, nil
}

// videoExtForMime 按 MIME 类型给出视频扩展名(未知类型返回空串)。
func videoExtForMime(mimeType string) string {
	switch strings.ToLower(mimeType) {
	case "video/mp4":
		return ".mp4"
	case "video/quicktime":
		return ".mov"
	case "video/x-matroska":
		return ".mkv"
	case "video/webm":
		return ".webm"
	case "video/x-msvideo":
		return ".avi"
	case "video/x-flv":
		return ".flv"
	}
	return ""
}

// videoExtForName 按文件名给出视频扩展名(不是已知视频扩展名时按 .mp4 处理)。
func videoExtForName(name string) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	switch ext {
	case ".mp4", ".m4v", ".mov", ".mkv", ".webm", ".avi", ".flv":
		return ext
	}
	return ".mp4"
}
