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
 *   - 图片文件 → 读成 data URI,作为输入区图片附件(发送时只发路径)
 *   - 视频文件 → 探测时长 + 抽首帧缩略图,作为输入区视频附件(发送时只附路径)
 *   - 其它文件 / 文件夹 → 作为文件附件(只带路径,发送时由模型自行决定用 ls/read 查看)
 *
 * 附件按钮(PickAttachments)与剪贴板粘贴(PasteClipboardAttachments)共用同一套分流规则。
 */

// maxDropItems 单次拖放处理的条目上限,防止一次拖入上万个文件把界面卡死。
const maxDropItems = 200

// DroppedPaths 一次拖放的分流结果。
type DroppedPaths struct {
	// Images 图片文件(已读取预览 data URI),前端追加到输入区附件
	Images []PickedImage `json:"images"`
	// Videos 视频文件(含首帧缩略图与时长),前端追加到输入区视频附件
	Videos []PickedVideo `json:"videos"`
	// Files 文件与文件夹附件(只带路径与名称,不预读内容)
	Files []PickedFile `json:"files"`
	// Paths 其它文件与文件夹的绝对路径(与 Files 同源,供旧调用方使用)
	Paths []string `json:"paths"`
	// Errors 被忽略条目的说明(过多、读取失败等)
	Errors []string `json:"errors"`
}

// PickedFile 一个文件或文件夹附件。
// 只带路径与名称、不预读内容:发送时把路径清单前置进用户请求,
// 由模型自行决定用 ls / read / view_image 等工具查看。
type PickedFile struct {
	// Path 绝对路径(文件夹即目录本身)
	Path string `json:"path"`
	// Name 显示用名称(末级文件名/目录名)
	Name string `json:"name"`
	// IsDir 是否为文件夹
	IsDir bool `json:"isDir"`
}

// addFile 把路径记入结构化 Files(同时填兼容用的 Paths)。
func (d *DroppedPaths) addFile(path string, isDir bool) {
	d.Files = append(d.Files, PickedFile{Path: path, Name: filepath.Base(path), IsDir: isDir})
	d.Paths = append(d.Paths, path)
}

// HandleDroppedPaths 分流一次拖放的路径列表。
// 目录与图片/视频以外的文件都作为路径返回;图片读取失败时降级为路径(仍可让模型按路径处理)。
// convId 保留在签名里(调用方统一传),但当前分流不再按对话落盘:四类路径都原样返回。
func (a *App) HandleDroppedPaths(convId string, paths []string) DroppedPaths {
	return a.classifyPaths(convId, paths)
}

// classifyPaths 按扩展名把一批本地路径分流成「图片附件 / 视频附件 / 待插入路径」。
// 拖放(HandleDroppedPaths)与文件对话框选择(PickAttachments)共用同一套规则,
// 保证两条入口的行为完全一致。
//
// 四类路径一律**不复制**,只把用户给的绝对路径原样带回:消息里记的就是用户自己的文件,
// 发送时清单里也只是这个地址。旧做法要把图片/视频再复制一份进
// %AppData%\Felix\attachments\<对话id>\,既多占一份磁盘,又让模型看到的路径与用户
// 实际位置对不上。剪贴板位图(只有像素没有路径,见 pasteimage.go)仍要落盘,那是唯一
// 的物化位置。
func (a *App) classifyPaths(convId string, paths []string) DroppedPaths {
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
			out.addFile(abs, true)
			continue
		}
		if isVideoPath(abs) {
			if info.Size() > video.MaxSourceBytes {
				out.Errors = append(out.Errors, filepath.Base(abs)+":"+fmt.Sprintf("视频超过 %d MB 上限", video.MaxSourceBytes>>20))
				continue
			}
			// 不复制:直接用原绝对路径(用户要求「只附带地址」)。
			// 代价是用户移动/删除文件后路径失效,但省掉一份与源文件同体积的副本。
			if !videoToolReady {
				videoTool, videoToolErr = video.NewTool(a.loadSettings().FFmpegPath)
				videoToolReady = true
			}
			pv := PickedVideo{Path: abs, Name: filepath.Base(abs)}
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
			out.addFile(abs, false)
			continue
		}
		if info.Size() > maxImageBytes {
			out.addFile(abs, false)
			out.Errors = append(out.Errors, filepath.Base(abs)+":图片超过 20MB 上限(已作为路径插入)")
			continue
		}
		// 同视频:不复制,直接用原路径
		pi := PickedImage{Path: abs, Name: filepath.Base(abs)}
		uri, err := imageDataURI(abs)
		if err != nil {
			// 图片过大/读不出来:退化为路径附件,模型仍可用工具读取
			out.addFile(abs, false)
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
