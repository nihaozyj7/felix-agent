package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"felix/video"
)

/* ================= 拖放文件/文件夹 =================
 *
 * WebView 里的 JS 拿不到拖入文件的真实路径(File 对象无 path 属性),
 * 所以由宿主开启 Wails 的文件拖放(Options.DragAndDrop.EnableFileDrop),
 * 拖放结束通过 wails:file-drop 事件把真实路径交给前端;前端把路径列表
 * 回传本文件的 HandleDroppedPaths 做分流:
 *   - 图片文件 → 读成 data URI,作为输入区附件(发送时按模型能力直发 vision 或转路径文本)
 *   - 视频文件 → 探测时长 + 抽首帧缩略图,作为输入区视频附件(发送时只附路径)
 *   - 其它文件 / 文件夹 → 原样作为路径列表,前端插入输入框成为文本
 */

// maxDropItems 单次拖放处理的条目上限,防止一次拖入上万个文件把界面卡死。
const maxDropItems = 200

// DroppedPaths 一次拖放的分流结果。
type DroppedPaths struct {
	// Images 图片文件(已读取预览 data URI),前端追加到输入区附件
	Images []PickedImage `json:"images"`
	// Videos 视频文件(含首帧缩略图与时长),前端追加到输入区视频附件
	Videos []PickedVideo `json:"videos"`
	// Paths 其它文件与文件夹的绝对路径,前端插入输入框
	Paths []string `json:"paths"`
	// Errors 被忽略条目的说明(过多、读取失败等)
	Errors []string `json:"errors"`
}

// HandleDroppedPaths 分流一次拖放的路径列表。
// 目录与图片/视频以外的文件都作为路径返回;图片读取失败时降级为路径(仍可让模型按路径处理)。
func (a *App) HandleDroppedPaths(paths []string) DroppedPaths {
	return a.classifyPaths(paths)
}

// classifyPaths 按扩展名把一批本地路径分流成「图片附件 / 视频附件 / 待插入路径」。
// 拖放(HandleDroppedPaths)与文件对话框选择(PickAttachments)共用同一套规则,
// 保证两条入口的行为完全一致。
func (a *App) classifyPaths(paths []string) DroppedPaths {
	out := DroppedPaths{}
	seen := make(map[string]bool, len(paths))
	// 视频探测(时长/缩略图)只在真的拖入视频时才建工具,避免无谓的 ffmpeg 查找
	var videoTool video.Tool
	var videoToolErr error
	videoToolReady := false
	for i, raw := range paths {
		if i >= maxDropItems {
			out.Errors = append(out.Errors, "条目超过 "+strconv.Itoa(maxDropItems)+" 个,其余已忽略")
			break
		}
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			out.Errors = append(out.Errors, p+":路径无效")
			continue
		}
		abs = filepath.Clean(abs)
		if seen[abs] {
			continue // 同一路径拖多次只处理一次
		}
		seen[abs] = true

		info, err := os.Stat(abs)
		if err != nil {
			out.Errors = append(out.Errors, abs+":无法访问")
			continue
		}
		if info.IsDir() {
			out.Paths = append(out.Paths, abs)
			continue
		}
		if isVideoPath(abs) {
			if !videoToolReady {
				videoTool, videoToolErr = video.NewTool(a.loadSettings().FFmpegPath)
				videoToolReady = true
			}
			pv := PickedVideo{Path: abs, Name: filepath.Base(abs)}
			if info.Size() > video.MaxSourceBytes {
				out.Errors = append(out.Errors, pv.Name+":"+fmt.Sprintf("视频超过 %d MB 上限", video.MaxSourceBytes>>20))
				continue
			}
			if videoToolErr == nil {
				// 探测带超时:ffmpeg 卡住时不能让附件流程挂死(缩略图为空即可)
				probeCtx, cancel := videoProbeContext()
				if probed, perr := videoTool.Probe(probeCtx, abs); perr == nil {
					pv.DurationSec = probed.Duration.Seconds()
				}
				cancel()
				pv.Thumb = videoThumbnail(videoTool, abs)
			}
			out.Videos = append(out.Videos, pv)
			continue
		}
		if !isImagePath(abs) {
			out.Paths = append(out.Paths, abs)
			continue
		}
		pi := PickedImage{Path: abs, Name: filepath.Base(abs)}
		uri, err := imageDataURI(abs)
		if err != nil {
			// 图片过大/读不出来:退化为路径文本,模型仍可用工具读取
			out.Paths = append(out.Paths, abs)
			out.Errors = append(out.Errors, pi.Name+":"+err.Error()+"(已作为路径插入)")
			continue
		}
		pi.DataURI = uri
		out.Images = append(out.Images, pi)
	}
	return out
}

// isImagePath 按扩展名判断是否图片(与文件选择框的过滤保持一致)。
func isImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return true
	}
	return false
}

// isVideoPath 按扩展名判断是否视频(与 attachpick.go 文件对话框的 videoExtensions 保持一致)。
func isVideoPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v", ".mov", ".mkv", ".webm", ".avi", ".flv":
		return true
	}
	return false
}
