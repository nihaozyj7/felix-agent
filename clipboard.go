package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

/*
 * 剪贴板「任意对象」粘贴
 *
 * WebView2 里 JS 的 File 对象没有真实路径,文件夹更是完全读不到内容,
 * 所以「从资源管理器复制一个文件/文件夹后按 Ctrl+V」这条路前端走不通。
 * 由宿主直接读 Windows 剪贴板:
 *   1. CF_HDROP 格式(资源管理器复制文件/文件夹时写的就是它)→ 路径列表,
 *      再走与拖放、文件对话框完全一致的 classifyPaths 分流;
 *   2. 没有 CF_HDROP 但剪贴板里是**图片对象**(从网页、微信、Word、截图工具里
 *      复制的位图,只有像素没有路径)→ 直接把位图落盘成 PNG 附件
 *      (读取见 clipboard_windows.go,解码见 clipboard_bitmap.go)。
 *
 * 两样都没有时返回 HasFiles=false / HasImages=false,前端回退到原有逻辑:
 * 纯文本照常粘贴,WebView 层仍能读到的截图仍走 SavePastedImage。
 */

// ClipboardAttachments 一次剪贴板粘贴的分流结果。
type ClipboardAttachments struct {
	DroppedPaths
	// HasFiles 剪贴板里是否存在文件格式(CF_HDROP)。
	HasFiles bool `json:"hasFiles"`
	// HasImages 剪贴板里是否存在可直接落盘的位图对象(CF_DIB / "PNG" 等)。
	HasImages bool `json:"hasImages"`
}

// clipboardFilePathReader 从系统剪贴板读取文件路径列表。
// 声明成变量以便测试注入,生产走 Win32 的 CF_HDROP(见 clipboard_windows.go)。
var clipboardFilePathReader = readClipboardFilesFromOS

// clipboardImageReader 从系统剪贴板读取位图数据,返回 (原始字节, 格式)。
// 格式为 "png" / "jpeg"(内容已是完整图片文件)或 "dib"(需 dibToPNG 解码);
// 剪贴板里没有图片时返回空字节。同样声明成变量以便测试注入。
var clipboardImageReader = readClipboardImageFromOS

// PasteClipboardAttachments 读取剪贴板里的文件/文件夹/图片并分流成附件。
// convId 决定落盘的位图落到哪个对话的附件目录。
func (a *App) PasteClipboardAttachments(convId string) ClipboardAttachments {
	paths, err := clipboardFilePathReader()
	if err == nil && len(paths) > 0 {
		return ClipboardAttachments{DroppedPaths: a.classifyPaths(convId, paths), HasFiles: true}
	}
	// 没有文件路径:再试试剪贴板里是不是图片对象
	picked, hasImage, imgErr := a.saveClipboardBitmap(convId)
	if hasImage {
		out := ClipboardAttachments{HasImages: true}
		if picked.Error != "" || imgErr != nil {
			msg := picked.Error
			if msg == "" {
				msg = imgErr.Error()
			}
			out.Errors = []string{msg}
			return out
		}
		out.Images = []PickedImage{picked}
		return out
	}
	if err != nil {
		return ClipboardAttachments{DroppedPaths: DroppedPaths{Errors: []string{err.Error()}}}
	}
	return ClipboardAttachments{}
}

// saveClipboardBitmap 读剪贴板里的位图并落盘成附件文件。
// 第二个返回值表示剪贴板里是否真的有图片对象(false = 没有,调用方继续走原逻辑)。
// 解析失败时第一个返回值的 Error 非空,但仍然算「有图片」——否则前端会再试一遍
// WebView 那套注定失败的逻辑,把错误吞掉。
func (a *App) saveClipboardBitmap(convId string) (PickedImage, bool, error) {
	data, kind, err := clipboardImageReader()
	if err != nil {
		return PickedImage{}, false, err
	}
	if len(data) == 0 {
		return PickedImage{}, false, nil
	}
	ext := ".png"
	switch kind {
	case "png":
		// 已是完整 PNG 文件,原样保存
	case "jpeg":
		ext = ".jpg"
	case "dib":
		png, derr := dibToPNG(data)
		if derr != nil {
			return PickedImage{Error: "剪贴板图片无法解析:" + derr.Error()}, true, nil
		}
		data = png
	default:
		return PickedImage{Error: "不支持的剪贴板图片格式:" + kind}, true, nil
	}
	picked, werr := savePastedImageBytes(convId, data, ext)
	if werr != nil {
		return PickedImage{Error: werr.Error()}, true, nil
	}
	return picked, true, nil
}

// savePastedImageBytes 把粘贴得到的图片字节写到该对话的附件目录。
// 剪贴板位图没有源文件路径,落盘是它唯一的物化位置(理由见 pasteimage.go)。
func savePastedImageBytes(convId string, data []byte, ext string) (PickedImage, error) {
	if len(data) == 0 {
		return PickedImage{}, errors.New("图片内容为空")
	}
	if len(data) > maxImageBytes {
		return PickedImage{}, fmt.Errorf("图片超过 %dMB 上限", maxImageBytes>>20)
	}
	dir, err := attachmentDir(convId)
	if err != nil {
		return PickedImage{}, errors.New("无法创建附件目录:" + err.Error())
	}
	dst := uniqueFilePath(dir, "剪贴板图片"+ext)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return PickedImage{}, errors.New("写入失败:" + err.Error())
	}
	return PickedImage{Path: dst, Name: filepath.Base(dst)}, nil
}
